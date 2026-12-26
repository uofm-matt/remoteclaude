"""The v1 contract (api/v1.yaml), held against a real server process in a sealed world.

Written from the document alone. V1Client.call checks each answer against it; the assertions
here are the rules a schema cannot say. The suite skips itself only for
the default Python launcher, which has no /api/v1. It speaks HTTPS and verifies the certificate.
A world per class.
"""

import importlib.util
import json
import os
import socket
import ssl
import shutil
import subprocess
import threading
import time
import unittest
from concurrent.futures import ThreadPoolExecutor
from datetime import UTC, datetime
from email.utils import parsedate_to_datetime
from urllib.parse import quote

NEEDS = ("yaml", "jsonschema", "openapi_spec_validator")
if missing := [m for m in NEEDS if not importlib.util.find_spec(m)]:
    raise unittest.SkipTest(f"needs {', '.join(missing)}")

from tests.contract import spec
from tests.contract.pairing import GoogleAwayRules, PairingRules
from tests.contract.world import DEVICE_TOKEN, OTHER_DEVICE_TOKEN, TOKEN, World

ROOT = os.geteuid() == 0
NOT_ROOT = unittest.skipIf(ROOT, "root can write anywhere")
JSON = {"Content-Type": "application/json"}
STREAM = {"Content-Type": "application/octet-stream"}
PROBLEM = "application/problem+json"
# Documented answers that no sealed world can provoke: a session that survives a kill.
UNREACHABLE = {("POST", "/stop", 409)}
served = threading.Event()


def dumps(obj: object) -> bytes:
    return json.dumps(obj).encode()


def plain(world: World, method: str, path: str, body: bytes | None = None):
    """One v1 request over plain HTTP, with a good token."""
    return spec.Client(world).raw(
        method, f"/api/v1{path}", body, {"Authorization": f"Bearer {DEVICE_TOKEN}"}
    )


class V1Case(unittest.TestCase):
    """One world for the class, made richer by populate()."""

    world: World
    client: spec.V1Client

    @classmethod
    def setUpClass(cls) -> None:
        cls.world = cls.enterClassContext(World())
        cls.client = spec.V1Client(cls.world)
        # Only the default server may lack v1. Asking a server whether it has one would let a
        # broken one skip its own test.
        if not os.environ.get("RC_CONTRACT_CMD"):
            raise unittest.SkipTest("the Python launcher does not serve /api/v1")
        served.set()
        cls.populate()

    @classmethod
    def populate(cls) -> None:
        cls.world.project("alpha", git=True)

    def status(self) -> dict:
        return self.client.get("/status").json

    def project(self, pid: str) -> dict | None:
        return next((p for p in self.status()["projects"] if p["id"] == pid), None)

    def post(self, path: str, obj: object, **query: str) -> spec.Reply:
        return self.client.call("POST", path, dumps(obj), headers=JSON, **query)

    def put(self, path: str, obj: object, **query: str) -> spec.Reply:
        return self.client.call("PUT", path, dumps(obj), headers=JSON, **query)

    def problem(self, reply: spec.Reply, status: int) -> None:
        self.assertEqual(reply.status, status, reply.body)
        self.assertEqual(reply.headers.get_content_type(), PROBLEM)
        self.assertTrue(reply.json["detail"])


class Bodies(V1Case):
    def test_members_are_matched_exactly_and_once(self):
        (self.world.projects / "plain").mkdir(exist_ok=True)
        for raw in (
            b'{"Project": "plain"}',
            b'{"project": "plain", "project": "plain"}',
            b'{"project": "plain"} }',
            b'{"project": "plain", "extra": 1}',
        ):
            with self.subTest(raw=raw):
                reply = self.client.call("POST", "/launch", raw, headers=JSON)
                self.problem(reply, 400)


class Transport(V1Case):
    def test_plain_http_is_a_403_for_every_operation_and_does_nothing(self):
        (self.world.share / "keep.txt").write_text("keep")
        routes = {(method, path) for method, path, _ in spec.documented("v1")}
        for method, path in sorted(routes | {("GET", "/nope"), ("GET", "")}):
            body = b"{}" if method in ("POST", "PUT") else None
            with self.subTest(method=method, path=path):
                reply = plain(self.world, method, path, body)
                self.problem(reply, 403)
                if body:
                    self.assertEqual(reply.headers["Connection"], "close")
        self.problem(plain(self.world, "DELETE", "/file?path=keep.txt"), 403)
        self.assertTrue((self.world.share / "keep.txt").exists())
        for method in ("HEAD", "OPTIONS", "PATCH"):
            reply = plain(self.world, method, "/status")
            self.assertEqual(reply.status, 403, method)

    def test_a_header_cannot_claim_that_plain_http_was_https(self):
        for claim in (
            {"X-Forwarded-Proto": "https"},
            {"Forwarded": "proto=https"},
            {"X-Forwarded-Ssl": "on"},
        ):
            sent = {"Authorization": f"Bearer {DEVICE_TOKEN}"} | claim
            reply = spec.Client(self.world).raw("GET", "/api/v1/status", headers=sent)
            self.problem(reply, 403)

    def test_plain_http_does_not_say_whether_a_token_is_good(self):
        good = plain(self.world, "GET", "/status")
        bad = spec.Client(self.world).raw("GET", "/api/v1/status", headers={})
        self.assertEqual((good.status, good.body), (bad.status, bad.body))

    def test_a_renewed_certificate_is_served_without_a_restart(self):
        old = self.world.trust
        self.addCleanup(self.world.set_certificate)
        self.world.set_certificate()
        self.assertEqual(self.client.get("/status").status, 200)
        self.world.trust = old
        with self.assertRaises(ssl.SSLCertVerificationError):
            self.client.get("/status")

    def test_http_1_1_over_tls_1_3_is_all_it_speaks(self):
        ctx = ssl.create_default_context(cafile=self.world.root / "cert.pem")
        ctx.set_alpn_protocols(["h2", "http/1.1"])
        address = ("127.0.0.1", self.world.tls_port)
        with socket.create_connection(address, 10) as raw:
            with ctx.wrap_socket(raw, server_hostname="127.0.0.1") as s:
                self.assertEqual(s.version(), "TLSv1.3")
                self.assertEqual(s.selected_alpn_protocol(), "http/1.1")
        ctx.maximum_version = ssl.TLSVersion.TLSv1_2
        with socket.create_connection(address, 10) as raw:
            with self.assertRaises(ssl.SSLError):
                ctx.wrap_socket(raw, server_hostname="127.0.0.1")

    def test_the_old_routes_are_not_on_the_https_port(self):
        (self.world.share / "stays.txt").write_text("stays")
        for method, path in (
            ("GET", "/"),
            ("GET", f"/status?json=1&token={TOKEN}"),
            ("GET", "/files/stays.txt"),
            ("HEAD", "/files/stays.txt"),
            ("PUT", "/files/new.txt"),
            ("DELETE", "/files/stays.txt"),
        ):
            with self.subTest(method=method, path=path):
                conn = self.world.connect_tls()
                self.addCleanup(conn.close)
                body = b"x" if method == "PUT" else None
                conn.request(method, path, body, headers=spec.COOKIE)
                self.assertEqual(conn.getresponse().status, 404)
        there = {p.name for p in self.world.share.iterdir()}
        self.assertIn("stays.txt", there)
        self.assertNotIn("new.txt", there)
        conn = self.world.connect_tls()
        self.addCleanup(conn.close)
        conn.request("GET", "/version")
        self.assertEqual(conn.getresponse().status, 200)


class Access(V1Case):
    def test_without_a_token_every_path_is_a_401(self):
        for method, path, status in sorted(spec.documented("v1")):
            if status != 401:
                continue
            body = b"{}" if method in ("POST", "PUT") else None
            with self.subTest(method=method, path=path):
                reply = self.client.call(method, path, body, token=None)
                self.problem(reply, 401)
                self.assertEqual(reply.headers["WWW-Authenticate"], "Bearer")
                if body:
                    self.assertEqual(reply.headers["Connection"], "close")

    def test_an_unknown_path_is_a_401_without_a_token_and_a_404_with_one(self):
        for target in (
            "/api/v1/nope",
            "/api/v1/",
            "/api/v1/status/x",
            "/api/v1/status/",
            "/api/v1/../status",
        ):
            for method in ("GET", "POST", "PUT", "DELETE", "HEAD", "OPTIONS", "PATCH"):
                with self.subTest(target=target, method=method):
                    reply = self.client.raw(method, target, token=None)
                    self.assertEqual(reply.status, 401)
                    self.assertEqual(reply.headers["WWW-Authenticate"], "Bearer")
        for target in ("/api/v1/nope", "/api/v1/status/x", "/api/v1/launch/"):
            self.assertEqual(self.client.raw("GET", target).status, 404, target)

    def test_the_only_credential_is_a_live_device_token_as_a_bearer(self):
        cases = {
            "none": {},
            "wrong": {"Authorization": "Bearer rcd_nope"},
            "no prefix": {"Authorization": "Bearer " + DEVICE_TOKEN[4:]},
            "empty": {"Authorization": "Bearer "},
            "basic": {"Authorization": f"Basic {DEVICE_TOKEN}"},
            "bare": {"Authorization": DEVICE_TOKEN},
            "longer": {"Authorization": f"Bearer {DEVICE_TOKEN}x"},
            "shorter": {"Authorization": f"Bearer {DEVICE_TOKEN[:-1]}"},
            "legacy token": {"Authorization": f"Bearer {TOKEN}"},
            "cookie": {"Cookie": f"rc_token={DEVICE_TOKEN}"},
            "legacy cookie": {"Cookie": f"rc_token={TOKEN}"},
            "other header": {"X-Token": DEVICE_TOKEN},
        }
        for name, headers in cases.items():
            with self.subTest(name):
                reply = self.client.call("GET", "/status", token=None, headers=headers)
                self.problem(reply, 401)

    def test_a_token_in_the_address_is_no_credential(self):
        for key in ("token", "access_token", "rc_token"):
            for value in (DEVICE_TOKEN, TOKEN):
                reply = self.client.raw(
                    "GET", f"/api/v1/status?{key}={value}", token=None
                )
                self.assertEqual(reply.status, 401, key)

    def test_a_bad_bearer_beside_a_cookie_still_loses(self):
        headers = {"Authorization": "Bearer rcd_nope", "Cookie": f"rc_token={TOKEN}"}
        self.assertEqual(
            self.client.raw(
                "GET", "/api/v1/status", token=None, headers=headers
            ).status,
            401,
        )

    def test_a_revoked_token_stops_at_the_next_request(self):
        self.addCleanup(self.world.set_devices, DEVICE_TOKEN, OTHER_DEVICE_TOKEN)
        other = {"token": OTHER_DEVICE_TOKEN}
        self.assertEqual(self.client.call("GET", "/status", **{}).status, 200)
        self.assertEqual(self.client.raw("GET", "/api/v1/status", **other).status, 200)
        self.world.set_devices(DEVICE_TOKEN)
        self.assertEqual(self.client.raw("GET", "/api/v1/status", **other).status, 401)
        self.assertEqual(self.client.call("GET", "/status").status, 200)
        self.world.set_devices(OTHER_DEVICE_TOKEN)
        self.assertEqual(self.client.raw("GET", "/api/v1/status").status, 401)
        self.assertEqual(self.client.raw("GET", "/api/v1/status", **other).status, 200)

    def test_head_and_options_are_a_405_and_open_nothing(self):
        for path in sorted({p for _, p, _ in spec.documented("v1")}):
            for method in ("HEAD", "OPTIONS"):
                for extra in ({}, {"Origin": "http://example.com"}):
                    with self.subTest(method=method, path=path, extra=extra):
                        reply = self.client.raw(method, f"/api/v1{path}", headers=extra)
                        self.assertEqual(reply.status, 405)
                        self.assertEqual(reply.body == b"", method == "HEAD")
                        cors = [
                            h for h in reply.headers if h.lower().startswith("access-c")
                        ]
                        self.assertEqual(cors, [])

    def test_a_method_the_path_does_not_have_changes_nothing(self):
        before = self.status()
        for method, path in (
            ("GET", "/launch"),
            ("PUT", "/launch"),
            ("GET", "/stop"),
            ("DELETE", "/projects"),
            ("PUT", "/roots"),
            ("GET", "/settings"),
            ("POST", "/settings"),
            ("POST", "/status"),
            ("PUT", "/folder"),
            ("PATCH", "/file"),
            ("POST", "/upload"),
            ("DELETE", "/upload"),
            ("PUT", "/pairing"),
        ):
            with self.subTest(method=method, path=path):
                body = dumps({"project": "alpha", "name": "x", "fork": True})
                reply = self.client.raw(method, f"/api/v1{path}", body, headers=JSON)
                self.assertIn(reply.status, (404, 405))
        self.assertEqual(self.status(), before)
        self.assertFalse((self.world.projects / "x").exists())

    def test_a_json_body_over_64_kib_is_a_400_and_up_to_it_is_read(self):
        for method, path, big, ok, status in (
            ("POST", "/launch", {"project": "ghost"}, {"project": "ghost"}, 404),
            (
                "POST",
                "/stop",
                {"project": "g", "kind": "desk"},
                {"project": "g", "kind": "desk"},
                404,
            ),
            ("POST", "/projects", {"name": "toobig"}, {"name": "justfits"}, 200),
            ("PUT", "/settings", {"fork": False}, {"fork": False}, 204),
        ):

            def padded(obj: dict, size: int) -> bytes:
                return dumps(obj) + b" " * (size - len(dumps(obj)))

            with self.subTest(path=path):
                reply = self.client.call(method, path, padded(big, 65537), headers=JSON)
                self.problem(reply, 400)
                self.assertEqual(reply.headers["Connection"], "close")
                reply = self.client.call(method, path, padded(ok, 65536), headers=JSON)
                self.assertEqual(reply.status, status)
        self.assertFalse((self.world.projects / "toobig").exists())

    def test_an_unknown_query_parameter_is_a_400_everywhere(self):
        for method, path, body in (
            ("GET", "/status", None),
            ("POST", "/launch", dumps({"project": "alpha"})),
            ("POST", "/stop", dumps({"project": "alpha", "kind": "launcher"})),
            ("POST", "/projects", dumps({"name": "extra"})),
            ("PUT", "/settings", dumps({"fork": False})),
            ("GET", "/roots", None),
            ("POST", "/roots", dumps({"path": "/x"})),
            ("DELETE", "/roots", None),
            ("GET", "/folder", None),
            ("GET", "/file", None),
            ("DELETE", "/file", None),
            ("GET", "/upload", None),
            ("PUT", "/upload", b"x"),
            ("GET", "/pairing", None),
            ("POST", "/pairing", dumps({"name": "x"})),
            ("DELETE", "/pairing", None),
        ):
            query = {"bogus": "1"}
            if path in ("/file", "/upload") or (method, path) == ("DELETE", "/roots"):
                query |= {"path": "hello.txt"}
            if path == "/upload":
                query |= {"size_bytes": "1", "key": "k"}
            if method == "PUT" and path == "/upload":
                query |= {"offset": "0"}
            with self.subTest(method=method, path=path):
                # getStatus lists no 400, so it is read unchecked
                send = self.client.raw if path == "/status" else self.client.call
                if path == "/status":
                    reply = send(method, "/api/v1/status?bogus=1")
                else:
                    reply = send(method, path, body, headers=JSON, **query)
                self.problem(reply, 400)
        self.assertFalse((self.world.projects / "extra").exists())

    def test_one_connection_carries_many_requests(self):
        conn = self.world.connect_tls()
        self.addCleanup(conn.close)
        headers = {"Authorization": f"Bearer {DEVICE_TOKEN}"}
        for _ in range(3):
            conn.request("GET", "/api/v1/status", headers=headers)
            reply = conn.getresponse()
            reply.read()
            self.assertEqual(reply.status, 200)


class StatusView(V1Case):
    @classmethod
    def populate(cls):
        w = cls.world
        w.project("beta")
        w.project("Zeta")
        w.project("grp/gamma")
        w.project("alpha", git=True)
        (w.projects / "afile").write_text("not a project")

    def test_the_view(self):
        got = self.status()
        self.assertEqual(got["api"], 1)
        self.assertEqual(got["login"], "ok")
        self.assertIn(got["default_model"], [m["id"] for m in got["models"]])
        self.assertTrue(got["build"] and got["host"])
        self.assertEqual(set(got["settings"]), {"fork", "worktree"})
        self.assertEqual(
            [p["id"] for p in got["projects"]], ["Zeta", "alpha", "beta", "grp/gamma"]
        )
        for p in got["projects"]:
            self.assertEqual(p["sessions"], [], p)

    def test_projects_are_sorted_by_code_point(self):
        ids = [p["id"] for p in self.status()["projects"]]
        self.assertEqual(ids, sorted(ids))

    def test_an_unchanged_view_is_an_equal_answer(self):
        self.assertEqual(
            self.client.get("/status").body, self.client.get("/status").body
        )

    def test_git_state_is_there_only_for_the_top_of_a_work_tree(self):
        by = {p["id"]: p for p in self.status()["projects"]}
        self.assertEqual(by["alpha"]["git"], {"branch": "main", "dirty": False})
        for name in ("beta", "Zeta", "grp/gamma"):
            self.assertNotIn("git", by[name])
        (self.world.projects / "alpha" / "new.txt").write_text("x")
        self.addCleanup((self.world.projects / "alpha" / "new.txt").unlink)
        self.assertTrue(self.project("alpha")["git"]["dirty"])

    def test_a_login_that_is_out_is_said(self):
        with World('{"loggedIn": false}') as w:
            got = spec.V1Client(w).get("/status").json
            self.assertEqual(got["login"], "logged_out")


class Settings(V1Case):
    def stored(self) -> dict:
        return self.status()["settings"]

    def test_a_partial_update_changes_only_what_it_names(self):
        self.assertEqual(
            self.put("/settings", {"fork": True, "worktree": False}).status, 204
        )
        self.assertEqual(self.stored(), {"fork": True, "worktree": False})
        self.assertEqual(self.put("/settings", {"worktree": True}).status, 204)
        self.assertEqual(self.stored(), {"fork": True, "worktree": True})
        self.assertEqual(self.put("/settings", {"fork": False}).status, 204)
        self.assertEqual(self.stored(), {"fork": False, "worktree": True})
        self.assertEqual(self.put("/settings", {"worktree": False}).status, 204)
        self.assertEqual(self.stored(), {"fork": False, "worktree": False})

    def test_what_does_not_fit_is_a_400_and_changes_nothing(self):
        self.put("/settings", {"fork": True})
        for body in (
            b"{}",
            b"[]",
            b"null",
            b"",
            b"not json",
            b'{"fork": true',
            b'{"fork": true} x',
            dumps({"fork": 1}),
            dumps({"fork": "true"}),
            dumps({"fork": None}),
            dumps({"worktree": []}),
            dumps({"fork": False, "colour": "red"}),
            dumps({"colour": "red"}),
        ):
            with self.subTest(body=body):
                reply = self.client.call("PUT", "/settings", body, headers=JSON)
                self.problem(reply, 400)
        self.assertTrue(self.stored()["fork"])


class Sessions(V1Case):
    """The launches run together in populate(); each test reads its own outcome."""

    @classmethod
    def populate(cls):
        w = cls.world
        for name in ("plain", "grp/named", "deskside", "ext", "quiet", "race", "owned"):
            w.project(name)
        w.project("removed")
        (w.project("dies") / ".claude-dies").write_text("boom: no luck\n")
        (w.project("late") / ".claude-late").touch()
        cls.desk = w.session("deskside")
        cls.ext = w.session("ext", remote=True)
        cls.models = [m["id"] for m in spec.V1Client(w).get("/status").json["models"]]
        cls.default = spec.V1Client(w).get("/status").json["default_model"]
        cls.other = next(m for m in cls.models if m != cls.default)

        def launch(project: str, **member: object) -> spec.Reply:
            body = dumps({"project": project, **member})
            return spec.V1Client(w).call("POST", "/launch", body, headers=JSON)

        with ThreadPoolExecutor(8) as pool:
            jobs = {
                "plain": pool.submit(launch, "plain", model=None),
                "named": pool.submit(launch, "grp/named", model=cls.other),
                "dies": pool.submit(launch, "dies"),
                "removed": pool.submit(launch, "removed"),
                "late": pool.submit(launch, "late"),
                "desk": pool.submit(launch, "deskside"),
                "ext": pool.submit(launch, "ext"),
                **{f"race{n}": pool.submit(launch, "race") for n in range(3)},
            }
            cls.got = {name: job.result() for name, job in jobs.items()}
        cls.second = launch("plain", model=cls.other)

    def argv(self, proj: str) -> list[str]:
        return (self.world.projects / proj / ".claude-argv").read_text().splitlines()

    def model_of(self, proj: str) -> str:
        argv = self.argv(proj)
        return argv[argv.index("--model") + 1]

    def test_launched(self):
        got = self.got["plain"].json
        self.assertTrue(got["changed"])
        self.assertEqual(got["project"]["id"], "plain")
        (session,) = got["project"]["sessions"]
        self.assertEqual(session["kind"], "launcher")
        self.assertEqual(session["model"], self.default)
        self.assertEqual(self.project("plain")["sessions"][0]["kind"], "launcher")
        self.assertEqual(self.model_of("plain"), self.default)
        argv = self.argv("plain")
        self.assertTrue(argv[argv.index("--remote-control") + 1].endswith("/plain"))

    def test_the_model_asked_for_is_the_one_started(self):
        got = self.got["named"].json
        self.assertTrue(got["changed"])
        self.assertEqual(got["project"]["sessions"][0]["model"], self.other)
        self.assertEqual(self.model_of("grp/named"), self.other)

    def test_a_session_outlives_its_folder_and_can_still_be_stopped(self):
        shutil.rmtree(self.world.projects / "removed")
        self.assertEqual(self.project("removed")["sessions"][0]["kind"], "launcher")
        ids = [p["id"] for p in self.client.get("/status").json["projects"]]
        self.assertEqual(ids, sorted(ids))
        said = {"state": "working", "project": "removed", "ts": time.time()}
        state = self.world.states / "removed.json"
        state.write_bytes(dumps(said))
        body = dumps({"project": "removed", "kind": "launcher"})
        got = self.client.call("POST", "/stop", body, headers=JSON).json
        self.assertEqual((got["changed"], got["project"]["sessions"]), (True, []))
        self.assertFalse(state.exists())
        ids = [p["id"] for p in self.client.get("/status").json["projects"]]
        self.assertNotIn("removed", ids)

    def test_a_tmux_session_of_another_shape_is_not_the_launchers(self):
        for name in ("phantom extra", "a+b+c"):
            tmux = [self.world.tmux, "new-session", "-d", "-s", f"rc-{name}"]
            subprocess.run([*tmux, "sleep 60"], env=self.world.env, check=True)
        ids = {p["id"] for p in self.client.get("/status").json["projects"]}
        self.assertEqual(ids & {"phantom", "phantom extra", "a/b/c"}, set())

    def test_a_second_launch_starts_nothing_and_keeps_the_model(self):
        got = self.second.json
        self.assertFalse(got["changed"])
        (session,) = got["project"]["sessions"]
        self.assertEqual(session["model"], self.default)
        self.assertEqual(self.model_of("plain"), self.default)

    def test_launches_of_one_project_take_turns(self):
        changed = [self.got[f"race{n}"].json["changed"] for n in range(3)]
        self.assertEqual(sorted(changed), [False, False, True])
        for n in range(3):
            self.assertEqual(len(self.got[f"race{n}"].json["project"]["sessions"]), 1)

    def test_a_session_of_another_kind_is_left_alone(self):
        for name, kind in (("desk", "desk"), ("ext", "external")):
            got = self.got[name].json
            self.assertFalse(got["changed"])
            (session,) = got["project"]["sessions"]
            self.assertEqual(session, {"kind": kind, "state": "unknown"})
        self.assertIsNone(self.desk.poll())
        self.assertIsNone(self.ext.poll())
        self.assertFalse((self.world.projects / "deskside" / ".claude-argv").exists())

    def test_a_session_that_dies_is_a_409_with_the_last_line_it_printed(self):
        reply = self.got["dies"]
        self.problem(reply, 409)
        self.assertIn("boom: no luck", reply.json["detail"])
        self.assertEqual(self.project("dies")["sessions"], [])

    def test_a_session_that_dies_within_the_wait_is_a_409_too(self):
        reply = self.got["late"]
        self.problem(reply, 409)
        self.assertIn("late boom", reply.json["detail"])
        self.assertEqual(self.project("late")["sessions"], [])

    def test_states_are_known_ones(self):
        states = {"starting", "working", "waiting", "idle", "unknown"}
        for p in self.status()["projects"]:
            for session in p["sessions"]:
                self.assertIn(session["state"], states)
                self.assertEqual("model" in session, session["kind"] == "launcher")

    def test_what_does_not_fit_starts_nothing(self):
        for body in (
            {},
            {"project": None},
            {"project": 5},
            {"project": ["quiet"]},
            {"project": "quiet", "model": "no-such-model"},
            {"project": "quiet", "model": 5},
            {"project": "quiet", "model": "x" * 101},
            {"project": "quiet", "extra": 1},
            {"project": "x" * 512},
            [],
            "quiet",
            None,
        ):
            with self.subTest(body=body):
                self.problem(self.post("/launch", body), 400)
        for raw in (b"", b"{", b'{"project": "quiet"} {}'):
            with self.subTest(raw=raw):
                reply = self.client.call("POST", "/launch", raw, headers=JSON)
                self.problem(reply, 400)
        self.assertEqual(self.project("quiet")["sessions"], [])
        self.assertFalse((self.world.projects / "quiet" / ".claude-argv").exists())

    def test_an_unknown_project_is_a_404(self):
        for project in ("ghost", "../x", "grp", "grp/ghost", "afile", "plain/"):
            self.problem(self.post("/launch", {"project": project}), 404)
            kind = {"project": project, "kind": "launcher"}
            self.problem(self.post("/stop", kind), 404)

    def test_stop_names_the_kind_and_closes_only_that(self):
        w = self.world
        w.project("stopme")
        self.post("/launch", {"project": "stopme"})
        self.problem(self.post("/stop", {"project": "stopme"}), 400)
        self.problem(self.post("/stop", {"project": "stopme", "kind": "all"}), 400)
        self.problem(self.post("/stop", {"project": "stopme", "kind": None}), 400)
        self.problem(
            self.post("/stop", {"project": "stopme", "kind": "launcher", "x": 1}), 400
        )
        self.assertEqual(len(self.project("stopme")["sessions"]), 1)
        for other in ("desk", "external"):  # the launcher's own is a remote one too
            got = self.post("/stop", {"project": "stopme", "kind": other}).json
            self.assertFalse(got["changed"])
            self.assertEqual(got["project"]["sessions"][0]["kind"], "launcher")
        got = self.post("/stop", {"project": "stopme", "kind": "launcher"}).json
        self.assertTrue(got["changed"])
        self.assertEqual(got["project"], {"id": "stopme", "sessions": []})
        got = self.post("/stop", {"project": "stopme", "kind": "launcher"}).json
        self.assertFalse(got["changed"])
        self.assertEqual(self.project("stopme")["sessions"], [])

    def test_only_a_stop_that_says_external_closes_an_external_session(self):
        for other in ("launcher", "desk"):
            got = self.post("/stop", {"project": "ext", "kind": other}).json
            self.assertFalse(got["changed"])
            self.assertEqual(got["project"]["sessions"][0]["kind"], "external")
        self.assertIsNone(self.ext.poll())
        got = self.post("/stop", {"project": "ext", "kind": "external"}).json
        self.assertTrue(got["changed"])
        self.assertEqual(got["project"]["sessions"], [])
        self.ext.wait(5)
        got = self.post("/stop", {"project": "ext", "kind": "external"}).json
        self.assertFalse(got["changed"])

    def test_only_a_stop_that_says_desk_closes_a_desk_session(self):
        got = self.post("/stop", {"project": "deskside", "kind": "launcher"}).json
        self.assertFalse(got["changed"])
        self.assertIsNone(self.desk.poll())
        got = self.post("/stop", {"project": "grp/named", "kind": "desk"}).json
        self.assertFalse(got["changed"])
        self.assertEqual(self.project("grp/named")["sessions"][0]["kind"], "launcher")
        got = self.post("/stop", {"project": "deskside", "kind": "desk"}).json
        self.assertTrue(got["changed"])
        self.assertEqual(got["project"]["sessions"], [])
        self.desk.wait(5)

    def test_a_launch_after_a_stop_starts_again(self):
        self.world.project("again")
        self.assertTrue(self.post("/launch", {"project": "again"}).json["changed"])
        self.post("/stop", {"project": "again", "kind": "launcher"})
        self.assertTrue(self.post("/launch", {"project": "again"}).json["changed"])
        self.post("/stop", {"project": "again", "kind": "launcher"})


class Projects(V1Case):
    @classmethod
    def populate(cls):
        cls.world.project("grp/inside")
        (cls.world.projects / "afile").write_text("x")

    def test_create_makes_a_project_and_starts_nothing(self):
        got = self.post("/projects", {"name": "made"}).json
        self.assertTrue(got["changed"])
        self.assertEqual(got["project"]["id"], "made")
        self.assertEqual(got["project"]["sessions"], [])
        made = self.world.projects / "made"
        self.assertTrue((made / ".git").is_dir())
        self.assertTrue((made / "CLAUDE.md").is_file())
        self.assertFalse((made / ".claude-argv").exists())
        self.assertEqual(self.project("made")["sessions"], [])

    def test_create_leaves_an_existing_project_alone(self):
        self.post("/projects", {"name": "kept"})
        note = self.world.projects / "kept" / "CLAUDE.md"
        note.write_text("mine\n")
        got = self.post("/projects", {"name": "kept"}).json
        self.assertEqual(got["changed"], False)
        self.assertEqual(got["project"]["id"], "kept")
        self.assertEqual(note.read_text(), "mine\n")
        self.world.project("plainly")
        got = self.post("/projects", {"name": "plainly"}).json
        self.assertFalse(got["changed"])
        self.assertFalse((self.world.projects / "plainly" / "CLAUDE.md").exists())

    def test_a_name_that_is_taken_by_something_else_is_a_409(self):
        for name in ("grp", "afile"):
            with self.subTest(name):
                self.problem(self.post("/projects", {"name": name}), 409)
        self.assertEqual((self.world.projects / "afile").read_text(), "x")
        self.assertFalse((self.world.projects / "grp" / ".git").exists())

    def test_another_spelling_on_a_disk_that_ignores_case_is_a_409(self):
        self.world.project("Spelled")
        if not (self.world.projects / "sPELLED").exists():
            self.skipTest("this disk keeps case")
        self.problem(self.post("/projects", {"name": "sPELLED"}), 409)

    def test_what_does_not_fit_makes_nothing(self):
        before = sorted(p.name for p in self.world.projects.iterdir())
        for body in (
            {},
            {"name": None},
            {"name": 5},
            {"name": ""},
            {"name": "-x"},
            {"name": "_x"},
            {"name": ".x"},
            {"name": "a b"},
            {"name": "a/b"},
            {"name": "../x"},
            {"name": "x\n"},
            {"name": "é"},
            {"name": "a" * 256},
            {"name": "ok", "extra": 1},
            [],
            None,
        ):
            with self.subTest(body=body):
                self.problem(self.post("/projects", body), 400)
        self.assertEqual(sorted(p.name for p in self.world.projects.iterdir()), before)

    def test_the_longest_name_is_fine(self):
        name = "a" * 255
        self.assertTrue(self.post("/projects", {"name": name}).json["changed"])
        self.assertTrue((self.world.projects / name).is_dir())


class Roots(V1Case):
    """The world lets v1 touch the folders in `more`, and nothing else."""

    @classmethod
    def populate(cls):
        w = cls.world
        w.project("taken")
        for name in ("b", "a/one", "taken", "grp", ".hidden", "bad name"):
            (w.more / name).mkdir(parents=True)
        (w.more / "file").touch()
        outside = w.root / "outside"
        outside.mkdir()
        (w.more / "way-out").symlink_to(outside)

    def tearDown(self):
        (self.world.config / "roots.json").unlink(missing_ok=True)

    def roots(self) -> dict:
        return self.client.get("/roots").json

    def add(self, path: object) -> spec.Reply:
        return self.post("/roots", {"path": str(path)})

    def remove(self, path: object) -> spec.Reply:
        return self.client.call("DELETE", "/roots", path=str(path))

    def test_only_folders_that_can_be_a_root_are_offered(self):
        more = self.world.more
        offered = [str(more / "a"), str(more / "b")]
        self.assertEqual(self.roots(), {"roots": [], "offered": offered})

    def test_a_root_is_added_once_and_removed_and_its_folder_stays(self):
        a, b = self.world.more / "a", self.world.more / "b"
        for _ in range(2):
            self.assertEqual(self.add(a).status, 204)
            added = {
                "roots": [{"path": str(a), "removable": True}],
                "offered": [str(b)],
            }
            self.assertEqual(self.roots(), added)
            self.assertIsNotNone(self.project("a/one"))
        for _ in range(2):
            self.assertEqual(self.remove(a).status, 204)
            self.assertEqual(self.roots()["roots"], [])
            self.assertIsNone(self.project("a/one"))
        self.assertTrue((a / "one").is_dir())

    def test_a_path_that_was_not_offered_gets_one_answer_whatever_is_there(self):
        w = self.world
        said = set()
        for path in (
            w.root / "outside",
            w.more / "way-out",
            w.more / "nowhere",
            w.more / "a" / "one",
            w.more / "taken",
            w.more,
            w.projects,
            "/etc",
            "a",
            f"{w.more}/./a",
            f"{w.more}/a/",
        ):
            with self.subTest(path=path):
                reply = self.add(path)
                self.problem(reply, 409)
                said.add(reply.body)
        self.assertEqual(len(said), 1)
        self.assertFalse((w.config / "roots.json").exists())

    def test_a_root_set_on_the_computer_is_shown_and_stays(self):
        outside = self.world.root / "outside"
        self.world.config.joinpath("roots.json").write_text(json.dumps([str(outside)]))
        shown = [{"path": str(outside), "removable": False}]
        self.assertEqual(self.roots()["roots"], shown)
        self.assertEqual(self.add(outside).status, 204)
        self.problem(self.remove(outside), 409)
        self.assertEqual(self.roots()["roots"], shown)

    def test_removing_one_leaves_what_else_the_file_names(self):
        w = self.world
        listed = [str(w.root / "outside"), str(w.more / "b"), "/mnt/away", 7]
        w.config.joinpath("roots.json").write_text(json.dumps(listed))
        self.assertEqual(self.remove(w.more / "b").status, 204)
        left = json.loads(w.config.joinpath("roots.json").read_text())
        self.assertEqual(left, [listed[0], "/mnt/away", 7])

    def test_what_does_not_fit_is_a_400(self):
        for body in (
            {},
            {"path": ""},
            {"path": None},
            {"path": 1},
            {"path": "x" * 4097},
        ):
            with self.subTest(body=str(body)[:40]):
                self.problem(self.post("/roots", body), 400)
        self.problem(self.client.call("DELETE", "/roots"), 400)
        self.problem(self.client.call("DELETE", "/roots", path=""), 400)


class Unwritable(V1Case):
    @NOT_ROOT
    def test_a_disk_that_refuses_is_a_507(self):
        w = self.world
        before = self.status()["settings"]
        w.projects.chmod(0o555)
        self.addCleanup(w.projects.chmod, 0o755)
        self.problem(self.post("/projects", {"name": "nope"}), 507)
        for name in ("in", "out"):
            (w.more / name).mkdir()
        (w.config / "roots.json").write_text(json.dumps([str(w.more / "in")]))
        w.config.chmod(0o555)
        self.addCleanup(w.config.chmod, 0o755)
        self.problem(self.put("/settings", {"fork": True}), 507)
        self.problem(self.post("/roots", {"path": str(w.more / "out")}), 507)
        self.problem(self.client.call("DELETE", "/roots", path=str(w.more / "in")), 507)
        self.assertEqual(
            self.client.get("/roots").json["offered"], [str(w.more / "out")]
        )
        self.assertEqual(self.status()["settings"], before)
        w.share.joinpath("locked").mkdir()
        w.share.joinpath("locked").chmod(0o555)
        self.addCleanup(w.share.joinpath("locked").chmod, 0o755)
        self.problem(
            self.client.get("/upload", path="locked/x", size_bytes="1", key="k"), 507
        )
        reply = self.client.call(
            "PUT",
            "/upload",
            b"x",
            headers=STREAM,
            path="locked/x",
            size_bytes="1",
            key="k",
            offset="0",
        )
        self.problem(reply, 507)
        self.assertEqual(list(w.share.joinpath("locked").iterdir()), [])


class Folders(V1Case):
    @classmethod
    def populate(cls):
        s = cls.world.share
        outside = cls.world.root / "outside"
        outside.mkdir()
        (outside / "secret.txt").write_text("secret")
        (s / "hello.txt").write_text("hello\n")
        (s / "empty.bin").write_bytes(b"")
        (s / "sub").mkdir()
        (s / "sub" / "inner.txt").write_text("inner")
        (s / "sub" / "deep").mkdir()
        (s / "ünï cödé ✓.txt").write_text("u")
        (s / "a b.txt").write_text("space")
        (s / "a+b.txt").write_text("plus")
        (s / "unfinished.rcpart").write_text("partial")
        (s / "UPPER.RcPart").write_text("partial")
        (s / "link-in.txt").symlink_to("hello.txt")
        (s / "link-in-dir").symlink_to("sub")
        (s / "link-gone").symlink_to("nowhere")
        (s / "link-out.txt").symlink_to(outside / "secret.txt")
        (s / "link-out-dir").symlink_to(outside)
        (s / "link-abs-out").symlink_to(cls.world.root / "outside" / "secret.txt")
        (s / "sub" / "back-out").symlink_to("../../outside/secret.txt")
        os.mkfifo(s / "fifo")
        cls.bytes_name = None
        try:
            (s / os.fsdecode(b"bad-\xff-name")).write_text("x")
            cls.bytes_name = True
        except OSError:
            pass
        cls.outside = outside

    def names(self, **query: str) -> dict[str, dict]:
        got = self.client.get("/folder", **query)
        self.assertEqual(got.status, 200, got.body)
        return {e["name"]: e for e in got.json["items"]}

    def test_the_top_of_the_share(self):
        items = self.names()
        self.assertEqual(self.names(path=""), items)
        self.assertLessEqual(
            {
                "hello.txt",
                "empty.bin",
                "sub",
                "ünï cödé ✓.txt",
                "a b.txt",
                "a+b.txt",
                "link-in.txt",
                "link-in-dir",
            },
            set(items),
        )
        left_out = {
            "unfinished.rcpart",
            "UPPER.RcPart",
            "link-gone",
            "link-out.txt",
            "link-out-dir",
            "link-abs-out",
            "fifo",
        }
        self.assertEqual(left_out & set(items), set())
        self.assertEqual([n for n in items if n.startswith("bad-")], [])
        self.assertEqual(items["hello.txt"]["size_bytes"], 6)
        self.assertEqual(items["empty.bin"]["size_bytes"], 0)
        self.assertFalse(items["hello.txt"]["is_folder"])
        self.assertTrue(items["sub"]["is_folder"])
        self.assertNotIn("size_bytes", items["sub"])
        self.assertTrue(items["link-in-dir"]["is_folder"])
        self.assertEqual(items["link-in.txt"]["size_bytes"], 6)

    def test_modified_at_is_a_utc_time_that_matches_the_file(self):
        want = os.stat(self.world.share / "hello.txt").st_mtime
        stamp = self.names()["hello.txt"]["modified_at"]
        got = datetime.fromisoformat(stamp)
        self.assertEqual(got.utcoffset().total_seconds(), 0, stamp)
        self.assertLess(abs(got.timestamp() - want), 2)
        self.assertLess(abs(got.timestamp() - datetime.now(UTC).timestamp()), 3600)

    def test_a_subfolder_and_a_link_that_stays_inside(self):
        for path in ("sub", "link-in-dir"):
            self.assertEqual(set(self.names(path=path)), {"inner.txt", "deep"})

    def test_nothing_outside_the_share_is_there(self):
        for path in ("link-out-dir", "link-out.txt", "sub/back-out", "link-abs-out"):
            self.problem(self.client.get("/folder", path=path), 404)
        self.assertNotIn("back-out", self.names(path="sub"))

    def test_no_such_folder_a_file_and_a_listing_that_does_not_fit(self):
        for path in ("nope", "hello.txt", "sub/nope", "sub/inner.txt", "link-gone"):
            self.problem(self.client.get("/folder", path=path), 404)
        for path in (
            ".",
            "..",
            "sub/..",
            "sub/.",
            "../outside",
            "sub//deep",
            "/sub",
            "sub/",
            "x.rcpart",
            "sub/X.RCPART/y",
            "sub\x00",
            "a" * 4097,
        ):
            with self.subTest(path=path):
                self.problem(self.client.get("/folder", path=path), 400)

    def test_a_listing_may_say_it_was_cut_at_5000(self):
        big = self.world.share / "big"
        big.mkdir()
        for n in range(5001):
            (big / f"f{n}").touch()
        got = self.client.get("/folder", path="big").json
        self.assertEqual(len(got["items"]), 5000)
        self.assertTrue(got["truncated"])
        self.assertFalse(self.client.get("/folder", path="sub").json.get("truncated"))

    @NOT_ROOT
    def test_a_folder_the_account_cannot_read_is_a_403(self):
        locked = self.world.share / "locked"
        locked.mkdir()
        locked.chmod(0)
        self.addCleanup(locked.chmod, 0o755)
        self.problem(self.client.get("/folder", path="locked"), 403)


class Downloads(V1Case):
    DATA = bytes(range(256)) * 12000

    @classmethod
    def populate(cls):
        Folders.populate.__func__(cls)
        s = cls.world.share
        (s / "big.bin").write_bytes(cls.DATA)
        (s / "page.html").write_text("<p>hi</p>")
        (s / "data.json").write_text("{}")
        (s / "sub" / "héllo wörld.txt").write_text("hi")

    def download(self, path: str, **headers: str) -> spec.Reply:
        return self.client.call("GET", "/file", headers=headers, path=path)

    def test_a_file_comes_whole_as_octet_stream(self):
        reply = self.download("hello.txt")
        self.assertEqual(reply.status, 200)
        self.assertEqual(reply.body, b"hello\n")
        self.assertEqual(reply.headers.get_content_type(), "application/octet-stream")
        self.assertEqual(reply.headers["Content-Length"], "6")
        disposition = reply.headers["Content-Disposition"]
        self.assertEqual(disposition, "attachment; filename*=UTF-8''hello.txt")
        want = os.stat(self.world.share / "hello.txt").st_mtime
        stamp = parsedate_to_datetime(reply.headers["Last-Modified"])
        self.assertLess(abs(stamp.timestamp() - want), 2)

    def test_every_type_is_octet_stream(self):
        for name in ("page.html", "data.json", "hello.txt", "empty.bin"):
            reply = self.download(name)
            self.assertEqual(
                reply.headers.get_content_type(), "application/octet-stream"
            )
        self.assertEqual(self.download("empty.bin").body, b"")

    def test_the_name_is_the_last_one_percent_encoded(self):
        disposition = self.download("sub/héllo wörld.txt").headers[
            "Content-Disposition"
        ]
        want = "attachment; filename*=UTF-8''" + quote("héllo wörld.txt", safe="")
        self.assertEqual(disposition, want)
        self.assertEqual(self.download("ünï cödé ✓.txt").body, b"u")

    def test_a_plus_in_the_address_is_a_space(self):
        self.assertEqual(
            self.client.raw("GET", "/api/v1/file?path=a+b.txt").body, b"space"
        )
        self.assertEqual(
            self.client.raw("GET", "/api/v1/file?path=a%20b.txt").body, b"space"
        )
        self.assertEqual(
            self.client.raw("GET", "/api/v1/file?path=a%2Bb.txt").body, b"plus"
        )

    def test_a_large_file_comes_whole_and_range_is_ignored(self):
        reply = self.download("big.bin", Range="bytes=100-199")
        self.assertEqual(reply.status, 200)
        self.assertEqual(reply.headers["Content-Length"], str(len(self.DATA)))
        self.assertNotIn("Content-Range", reply.headers)
        self.assertEqual(reply.body, self.DATA)
        self.assertEqual(
            self.download("big.bin", Range="bytes=999999999-").body, self.DATA
        )

    def test_a_link_that_stays_inside_is_followed_under_its_own_name(self):
        reply = self.download("link-in.txt")
        self.assertEqual(reply.body, b"hello\n")
        self.assertIn("link-in.txt", reply.headers["Content-Disposition"])
        self.assertEqual(self.download("link-in-dir/inner.txt").body, b"inner")

    def test_what_is_not_there_is_a_404(self):
        for path in (
            "nope",
            "sub",
            "sub/deep",
            "sub/nope/x",
            "hello.txt/x",
            "link-gone",
            "link-out.txt",
            "link-out-dir/secret.txt",
            "sub/back-out",
            "link-abs-out",
        ):
            with self.subTest(path=path):
                self.problem(self.download(path), 404)

    def test_a_path_that_does_not_fit_is_a_400(self):
        paths = (
            "",
            ".",
            "..",
            "sub/..",
            "sub/../hello.txt",
            "./hello.txt",
            "sub/./inner.txt",
            "../outside/secret.txt",
            "/hello.txt",
            "hello.txt/",
            "sub//inner.txt",
            "unfinished.rcpart",
            "UPPER.RcPart",
            "x.RCPART",
            "sub/y.rcPart",
            "a.rcpart/b",
            "hello\x00.txt",
            "a" * 4097,
        )
        for path in paths:
            with self.subTest(path=path):
                self.problem(self.download(path), 400)
        self.problem(self.client.call("GET", "/file"), 400)

    @NOT_ROOT
    def test_a_file_the_account_cannot_read_is_a_403(self):
        locked = self.world.share / "locked.txt"
        locked.write_text("x")
        locked.chmod(0)
        self.addCleanup(locked.chmod, 0o644)
        self.problem(self.download("locked.txt"), 403)

    def test_delete_takes_a_file_and_never_a_folder(self):
        s = self.world.share
        (s / "gone.txt").write_text("x")
        reply = self.client.call("DELETE", "/file", path="gone.txt")
        self.assertEqual((reply.status, reply.body), (204, b""))
        self.assertFalse((s / "gone.txt").exists())
        self.problem(self.client.call("DELETE", "/file", path="gone.txt"), 404)
        self.problem(self.client.call("DELETE", "/file", path="sub/deep"), 404)
        self.problem(self.client.call("DELETE", "/file", path="sub"), 404)
        self.assertTrue((s / "sub" / "deep").is_dir())

    def test_delete_refuses_what_does_not_fit_and_what_is_outside(self):
        s = self.world.share
        for path in (
            "",
            ".",
            "sub/..",
            "unfinished.rcpart",
            "UPPER.RcPart",
            "x.RcPart",
        ):
            self.problem(self.client.call("DELETE", "/file", path=path), 400)
        self.assertTrue((s / "unfinished.rcpart").exists())
        for path in ("link-out.txt", "link-out-dir/secret.txt", "sub/back-out"):
            self.problem(self.client.call("DELETE", "/file", path=path), 404)
        self.assertTrue((self.outside / "secret.txt").exists())
        self.assertTrue((s / "link-out.txt").is_symlink())

    def test_a_query_that_does_not_parse_is_a_400_and_deletes_nothing(self):
        # the first pair is fine, the second is not: neither may act alone
        (self.world.share / "victim.txt").write_text("keep")
        reply = self.client.raw("DELETE", "/api/v1/file?path=victim.txt&path=%ZZ")
        self.problem(reply, 400)
        self.assertTrue((self.world.share / "victim.txt").exists())

    def test_delete_of_a_link_inside_takes_the_link_and_not_its_target(self):
        s = self.world.share
        (s / "target.txt").write_text("keep")
        (s / "linked.txt").symlink_to("target.txt")
        self.assertEqual(
            self.client.call("DELETE", "/file", path="linked.txt").status, 204
        )
        self.assertFalse((s / "linked.txt").is_symlink())
        self.assertEqual((s / "target.txt").read_text(), "keep")

    @NOT_ROOT
    def test_delete_in_a_folder_the_account_cannot_write_is_a_403(self):
        folder = self.world.share / "frozen"
        folder.mkdir()
        (folder / "f.txt").write_text("x")
        folder.chmod(0o555)
        self.addCleanup(folder.chmod, 0o755)
        self.problem(self.client.call("DELETE", "/file", path="frozen/f.txt"), 403)
        self.assertTrue((folder / "f.txt").exists())


class Uploads(V1Case):
    DATA = bytes(range(256)) + b"tail-of-the-upload" * 4

    def query(
        self, path: str, size: int | None = None, key: str = "k1", **more
    ) -> dict:
        size = len(self.DATA) if size is None else size
        return {"path": path, "size_bytes": str(size), "key": key, **more}

    def listing(self, folder: str) -> list[str]:
        return [
            e["name"] for e in self.client.get("/folder", path=folder).json["items"]
        ]

    def where(self, path: str, **kw) -> dict:
        reply = self.client.call("GET", "/upload", **self.query(path, **kw))
        self.assertEqual(reply.status, 200, reply.body)
        return reply.json

    def send(self, path: str, body: bytes, offset: int, **kw) -> spec.Reply:
        query = self.query(path, **kw, offset=str(offset))
        return self.client.call("PUT", "/upload", body, headers=STREAM, **query)

    def share(self, name: str):
        return self.world.share / name

    def test_a_new_upload_has_nothing(self):
        (self.world.share / "newdir").mkdir()
        self.assertEqual(self.where("newdir/n.bin"), {"received": 0, "stored": False})
        self.assertEqual(list((self.world.share / "newdir").iterdir()), [])

    def test_the_whole_file_in_one_put(self):
        got = self.send("whole.bin", self.DATA, 0).json
        self.assertEqual(got, {"received": len(self.DATA), "stored": True})
        self.assertEqual(self.share("whole.bin").read_bytes(), self.DATA)
        self.assertEqual(self.where("whole.bin"), got)

    def test_in_pieces_and_nothing_shows_until_the_last(self):
        (self.world.share / "pieces").mkdir()
        path, n = "pieces/x.bin", len(self.DATA)
        got = self.send(path, self.DATA[:100], 0).json
        self.assertEqual(got, {"received": 100, "stored": False})
        self.assertEqual(self.where(path), got)
        self.assertFalse(self.share(path).exists())
        self.problem(self.client.get("/file", path=path), 404)
        self.assertEqual(self.listing("pieces"), [])
        got = self.send(path, self.DATA[100:200], 100).json
        self.assertEqual(got, {"received": 200, "stored": False})
        got = self.send(path, self.DATA[200:], 200).json
        self.assertEqual(got, {"received": n, "stored": True})
        self.assertEqual(self.share(path).read_bytes(), self.DATA)
        self.assertEqual(self.where(path), {"received": n, "stored": True})
        self.assertEqual(self.listing("pieces"), ["x.bin"])

    def test_a_wrong_offset_is_a_409_and_stores_nothing(self):
        self.send("gap.bin", self.DATA[:100], 0)
        for offset in (0, 50, 101, 200):
            with self.subTest(offset=offset):
                reply = self.send("gap.bin", self.DATA[:10], offset)
                self.problem(reply, 409)
        self.assertEqual(self.where("gap.bin")["received"], 100)
        self.assertFalse(self.share("gap.bin").exists())

    def test_a_second_client_goes_on_from_what_the_server_holds(self):
        self.send("resume.bin", self.DATA[:120], 0)
        held = self.where("resume.bin")["received"]
        got = self.send("resume.bin", self.DATA[held:], held).json
        self.assertTrue(got["stored"])
        self.assertEqual(self.share("resume.bin").read_bytes(), self.DATA)

    def test_a_body_that_is_cut_short_keeps_what_arrived(self):
        n = len(self.DATA)
        conn = self.world.connect_tls()
        query = "&".join(
            f"{k}={quote(v)}" for k, v in self.query("cut.bin", offset="0").items()
        )
        conn.putrequest("PUT", f"/api/v1/upload?{query}")
        conn.putheader("Authorization", f"Bearer {DEVICE_TOKEN}")
        conn.putheader("Content-Type", "application/octet-stream")
        conn.putheader("Content-Length", str(n))
        conn.endheaders()
        conn.send(self.DATA[:150])
        time.sleep(0.2)
        conn.sock.shutdown(socket.SHUT_RDWR)
        conn.close()
        held, deadline = -1, time.monotonic() + 5
        while time.monotonic() < deadline:
            time.sleep(0.2)
            now = self.where("cut.bin")["received"]
            if now == held and now > 0:
                break
            held = now
        self.assertTrue(0 < held <= 150, held)
        self.assertFalse(self.share("cut.bin").exists())
        got = self.send("cut.bin", self.DATA[held:], held).json
        self.assertTrue(got["stored"])
        self.assertEqual(self.share("cut.bin").read_bytes(), self.DATA)

    def test_a_body_longer_than_the_rest_is_a_400_whatever_its_length(self):
        # offset + Content-Length wraps past 2**63 if added: the check must not
        self.send("huge.bin", b"a", 0, size=2)
        conn = self.world.connect_tls()
        query = "&".join(
            f"{k}={quote(v)}"
            for k, v in self.query("huge.bin", size=2, offset="1").items()
        )
        conn.putrequest("PUT", f"/api/v1/upload?{query}")
        conn.putheader("Authorization", f"Bearer {DEVICE_TOKEN}")
        conn.putheader("Content-Type", "application/octet-stream")
        conn.putheader("Content-Length", str(2**63 - 1))
        conn.endheaders()
        conn.send(b"b" * 1000)
        reply = conn.getresponse()
        self.assertEqual(reply.status, 400, reply.read())
        conn.close()
        self.assertEqual(self.where("huge.bin", size=2)["received"], 1)

    def test_a_new_size_or_key_replaces_the_partial(self):
        self.send("swap.bin", self.DATA[:100], 0)
        self.assertEqual(
            self.where("swap.bin", key="k2"), {"received": 0, "stored": False}
        )
        self.assertEqual(
            self.where("swap.bin", size=len(self.DATA) + 1),
            {"received": 0, "stored": False},
        )
        self.problem(self.send("swap.bin", self.DATA[:10], 100, key="k2"), 409)
        self.send("swap.bin", b"Z" * 40, 0, key="k2")
        self.assertEqual(self.where("swap.bin", key="k2")["received"], 40)
        self.assertEqual(self.where("swap.bin", key="k1")["received"], 0)
        got = self.send("swap.bin", self.DATA, 0, key="k3").json
        self.assertTrue(got["stored"])
        self.assertEqual(self.share("swap.bin").read_bytes(), self.DATA)

    def test_a_file_is_replaced_only_when_the_new_one_is_whole(self):
        self.share("old.bin").write_bytes(b"old")
        self.send("old.bin", self.DATA[:100], 0)
        self.assertEqual(self.share("old.bin").read_bytes(), b"old")
        self.assertEqual(self.where("old.bin"), {"received": 100, "stored": False})
        self.send("old.bin", self.DATA[100:], 100)
        self.assertEqual(self.share("old.bin").read_bytes(), self.DATA)

    def test_the_newest_put_takes_over_and_the_older_one_stores_nothing_more(self):
        n = len(self.DATA)
        old = self.world.connect_tls()
        query = "&".join(
            f"{k}={quote(v)}" for k, v in self.query("race.bin", offset="0").items()
        )
        old.putrequest("PUT", f"/api/v1/upload?{query}")
        old.putheader("Authorization", f"Bearer {DEVICE_TOKEN}")
        old.putheader("Content-Length", str(n))
        old.endheaders()
        old.send(self.DATA[:50])
        held, deadline = 0, time.monotonic() + 5
        while held < 50 and time.monotonic() < deadline:
            time.sleep(0.1)
            held = self.where("race.bin")["received"]
        self.assertEqual(held, 50)
        got = self.send("race.bin", self.DATA[50:150], 50).json
        self.assertEqual(got, {"received": 150, "stored": False})
        old.send(b"Z" * (n - 50))
        old.close()
        time.sleep(0.5)
        self.assertEqual(self.where("race.bin")["received"], 150)
        got = self.send("race.bin", self.DATA[150:], 150).json
        self.assertTrue(got["stored"])
        self.assertEqual(self.share("race.bin").read_bytes(), self.DATA)

    def test_a_put_into_a_subfolder_and_a_missing_one(self):
        (self.world.share / "up").mkdir()
        self.assertTrue(self.send("up/x.bin", self.DATA, 0).json["stored"])
        self.assertEqual(self.share("up/x.bin").read_bytes(), self.DATA)
        outside = self.world.root / "outside"
        outside.mkdir()
        (self.world.share / "esc").symlink_to(outside)
        for path in ("no/x.bin", "up/no/x.bin", "up/x.bin/y", "esc/x.bin"):
            with self.subTest(path=path):
                self.problem(
                    self.client.call("GET", "/upload", **self.query(path)), 404
                )
                reply = self.send(path, b"x" * 5, 0)
                self.problem(reply, 404)
                self.assertEqual(reply.headers["Connection"], "close")
        self.assertFalse((self.world.share / "no").exists())
        self.assertEqual(list(outside.iterdir()), [])

    def test_a_folder_in_the_way_is_a_400_and_the_partial_goes(self):
        self.send("way.bin", self.DATA[:100], 0)
        self.share("way.bin").mkdir()
        self.problem(self.client.call("GET", "/upload", **self.query("way.bin")), 400)
        self.problem(self.send("way.bin", self.DATA[100:], 100), 400)
        self.share("way.bin").rmdir()
        self.assertEqual(self.where("way.bin")["received"], 0)

    def test_a_name_too_long_for_the_disk_is_a_400(self):
        self.problem(self.client.call("GET", "/upload", **self.query("n" * 300)), 400)

    def test_a_partial_is_not_something_delete_or_download_can_reach(self):
        self.send("kept.bin", self.DATA[:100], 0)
        self.problem(self.client.call("DELETE", "/file", path="kept.bin"), 404)
        self.assertEqual(self.where("kept.bin")["received"], 100)

    def test_stored_says_so_after_the_end_and_not_after_the_file_is_gone(self):
        self.send("done.bin", self.DATA, 0)
        self.assertTrue(self.where("done.bin")["stored"])
        self.assertEqual(
            self.client.call("DELETE", "/file", path="done.bin").status, 204
        )
        self.assertFalse(self.where("done.bin")["stored"])

    def test_a_new_key_starts_over_after_the_file_is_in_place(self):
        self.send("again.bin", self.DATA, 0)
        self.assertEqual(
            self.where("again.bin", key="k2"), {"received": 0, "stored": False}
        )
        self.assertEqual(self.share("again.bin").read_bytes(), self.DATA)

    def test_a_body_with_no_length_is_a_400_that_stores_nothing(self):
        query = self.query("chunked.bin", offset="0")
        reply = self.client.call(
            "PUT", "/upload", iter([b"abc"]), headers=STREAM, **query
        )
        self.problem(reply, 400)
        self.assertEqual(self.where("chunked.bin")["received"], 0)

    def test_a_body_past_the_size_is_a_400_that_stores_nothing(self):
        self.problem(self.send("past.bin", self.DATA + b"x", 0), 400)
        self.assertEqual(self.where("past.bin")["received"], 0)
        self.send("past.bin", self.DATA[:10], 0)
        self.problem(self.send("past.bin", self.DATA, 10), 400)
        self.assertEqual(self.where("past.bin")["received"], 10)
        self.assertFalse(self.share("past.bin").exists())

    def test_parameters_that_do_not_fit_are_a_400(self):
        (self.world.share / "pdir").mkdir()
        base = self.query("pdir/p.bin", offset="0")
        changes = [
            {"size_bytes": None},
            {"key": None},
            {"offset": None},
            {"path": None},
        ]
        changes += [
            {"size_bytes": v} for v in ("0", "-1", "x", "", "1.5", str(2**63), "1e3")
        ]
        changes += [{"offset": v} for v in ("-1", "x", "", "1.5")]
        changes += [{"key": v} for v in ("", "k" * 201)]
        changes += [
            {"path": v}
            for v in (
                "",
                ".",
                "..",
                "a/..",
                "x.rcpart",
                "X.RCPART",
                "a//b",
                "/a",
                "a/",
                "a\x00b",
            )
        ]
        for change in changes:
            query = {k: v for k, v in (base | change).items() if v is not None}
            with self.subTest(method="PUT", change=change):
                reply = self.client.call(
                    "PUT", "/upload", b"abc", headers=STREAM, **query
                )
                self.problem(reply, 400)
                self.assertEqual(reply.headers["Connection"], "close")
            if "offset" not in change:
                query.pop("offset")
                with self.subTest(method="GET", change=change):
                    self.problem(self.client.call("GET", "/upload", **query), 400)
        self.assertEqual(list((self.world.share / "pdir").iterdir()), [])

    def test_the_longest_key_is_fine(self):
        self.assertEqual(self.where("k.bin", key="é" * 200)["received"], 0)


class Pairing(PairingRules, V1Case):
    pass


class PairingWithGoogleAway(GoogleAwayRules, V1Case):
    pass


class WholeDocument(unittest.TestCase):
    def test_every_answer_it_lists_was_seen(self):
        """Needs the whole module to have run. Classes go by name, so this one is last."""
        if not served.is_set():
            self.skipTest("the server does not serve /api/v1")
        seen = spec.V1Client.seen
        missing = spec.documented("v1") - seen - UNREACHABLE
        if ROOT:
            missing = {m for m in missing if m[2] not in (403, 507)}
        self.assertEqual(missing, set())
