"""The launcher's HTTP contract, held against a real server process in a sealed world.

Every request goes over a socket, so the server may be written in anything: RC_CONTRACT_CMD
names one, and without it rc_launcher.py is tested. Client.call checks each answer against
api/current.yaml; the assertions here are the rules a schema cannot say. A world per class, and
the slow launches of a class run side by side.
"""

import contextlib
import importlib.util
import json
import shutil
import socket
import subprocess
import time
import unittest
from concurrent.futures import ThreadPoolExecutor
from urllib.parse import unquote

NEEDS = ("yaml", "jsonschema", "openapi_spec_validator")
if missing := [m for m in NEEDS if not importlib.util.find_spec(m)]:
    raise unittest.SkipTest(f"needs {', '.join(missing)}")

from tests.contract import spec
from tests.contract.world import TALKING_ABOUT_DIALOGS, TOKEN, World

HOUR_AGO = 3700
SET_COOKIE = {
    f"rc_token={TOKEN}".lower(),
    "httponly",
    "samesite=strict",
    "path=/",
    "max-age=31536000",
}
CHANGES = (
    "/launch?json=1&proj=alpha",
    "/stop?json=1&proj=alpha",
    "/create?proj=made",
    "/settings?name=fork&on=1",
)


class ContractCase(unittest.TestCase):
    """One world for the class, made richer by populate()."""

    world: World
    client: spec.Client

    @classmethod
    def setUpClass(cls) -> None:
        cls.world = cls.enterClassContext(World())
        cls.client = spec.Client(cls.world)
        cls.populate()

    @classmethod
    def populate(cls) -> None:
        cls.world.project("alpha", git=True)

    def status(self) -> dict:
        return self.client.get("/status").json

    def outcome(self, path: str, /, **query: str) -> dict:
        reply = self.client.get(path, **query)
        self.assertEqual(reply.status, 200)
        return reply.json


class Access(ContractCase):
    def test_every_route_but_version_needs_the_token(self):
        for method, path, status in sorted(spec.documented()):
            if status != 403:
                continue
            path = path.replace("{path}", "hello.txt")
            for headers in ({}, {"Cookie": "rc_token=wrong"}):
                with self.subTest(method=method, path=path, headers=headers):
                    body = b"x" if method == "PUT" else None
                    reply = self.client.call(method, path, body, headers)
                    self.assertEqual(reply.status, 403)
                    self.assertNotIn("Set-Cookie", reply.headers)
                    if method == "PUT":
                        self.assertEqual(reply.headers["Connection"], "close")

    def test_without_the_token_an_unknown_path_looks_like_any_other(self):
        for path in ("/nope", "/files/nope", "/launch?proj=ghost", "/version/"):
            self.assertEqual(self.client.raw("GET", path, headers={}).status, 403)
        self.assertEqual(self.client.raw("GET", "/nope").status, 404)

    def test_version_is_open(self):
        for query in ({}, {"token": "wrong"}):
            reply = self.client.call("GET", "/version", headers={}, **query)
            self.assertEqual(reply.status, 200)

    def test_the_token_counts_from_the_address_or_the_cookie(self):
        good, bad = TOKEN, "wrong"
        for query, cookie, status in (
            (good, None, 200),
            (good, f"rc_token={bad}", 200),
            (bad, f"rc_token={good}", 200),
            (None, f"other=1; rc_token={good};x=y", 200),
            (None, f"rc_token=\u00e9; rc_token={good}", 200),
            (bad, f"rc_token={bad}", 403),
            (None, good, 403),
        ):
            with self.subTest(query=query, cookie=cookie):
                headers = {"Cookie": cookie} if cookie else {}
                sent = {"token": query} if query else {}
                reply = self.client.call("GET", "/status", headers=headers, **sent)
                self.assertEqual(reply.status, status)

    def test_only_the_two_pages_set_the_cookie(self):
        (self.world.share / "a.txt").write_text("a")
        for path in ("/", "/files", "/files/"):
            reply = self.client.call("GET", path, headers={}, token=TOKEN)
            self.assertEqual((reply.status, path), (200, path))
            self.assertEqual(spec.cookie_parts(reply.headers["Set-Cookie"]), SET_COOKIE)
        for path in ("/status", "/version", "/files/a.txt", "/stop?proj=alpha"):
            sep = "&" if "?" in path else "?"
            reply = self.client.raw("GET", f"{path}{sep}token={TOKEN}", headers={})
            self.assertEqual((reply.status, path), (200, path))
            self.assertNotIn("Set-Cookie", reply.headers)

    def test_other_methods_change_nothing(self):
        before = self.status()
        for path in CHANGES:
            for method in ("HEAD", "POST", "PUT", "DELETE", "OPTIONS", "PATCH"):
                with self.subTest(method=method, path=path):
                    reply = self.client.raw(method, path)
                    if method != "HEAD":
                        self.assertIn(reply.status, (404, 405, 501))
        self.assertEqual(self.status(), before)
        self.assertFalse((self.world.projects / "made").exists())
        self.assertFalse((self.world.config / "settings.json").exists())

    def test_the_cookie_alone_changes_nothing(self):
        before = self.status()
        for path in CHANGES:
            with self.subTest(path=path):
                headers = {"Cookie": spec.COOKIE["Cookie"]}
                reply = self.client.raw("GET", path, headers=headers)
                self.assertEqual(reply.status, 403)
        self.assertEqual(self.status(), before)

    def test_no_answer_opens_the_routes_to_other_sites(self):
        for method in ("GET", "OPTIONS"):
            headers = {"Origin": "http://example.com", **spec.COOKIE}
            reply = self.client.raw(method, "/status", headers=headers)
            allowed = [h for h in reply.headers if h.lower().startswith("access-c")]
            self.assertEqual(allowed, [])

    def test_paths_match_exactly_and_never_redirect(self):
        for path in ("/status/", "/STATUS", "/filesomething", "/files/../status"):
            self.assertEqual(self.client.raw("GET", path).status, 404, path)

    def test_a_target_that_does_not_parse_is_refused(self):
        with socket.create_connection(("127.0.0.1", self.world.port), 10) as sock:
            sock.sendall(b"GET http://[ HTTP/1.1\r\nHost: x\r\n\r\n")
            self.assertRegex(sock.recv(100), rb"^HTTP/1\.1 4\d\d ")

    def test_one_connection_carries_many_requests(self):
        conn = self.world.connect()
        self.addCleanup(conn.close)
        ports = set()
        for method, path, body in (
            ("GET", "/nope", None),
            ("PUT", "/files/k.bin", b"one"),
            ("PUT", "/files/k.bin", b"two"),
            ("HEAD", "/files/k.bin", None),
            ("DELETE", "/files/nope", None),
            ("GET", "/files/k.bin", None),
        ):
            conn.request(method, path, body, spec.COOKIE)
            ports.add(conn.sock.getsockname()[1])
            last = conn.getresponse().read()
        self.assertEqual((len(ports), last), (1, b"two"))


class StatusView(ContractCase):
    @classmethod
    def populate(cls):
        w = cls.world
        w.project("alpha", git=True)
        (w.project("dirty", git=True) / "new.txt").write_text("x")
        tracked = w.project("tracked", git=True)
        (tracked / "f.txt").write_text("one")
        for args in (["add", "f.txt"], ["commit", "-qm", "one"]):
            ident = ["-c", "user.name=t", "-c", "user.email=t@example.com"]
            subprocess.run(["git", *ident, *args], cwd=tracked, env=w.env, check=True)
        (tracked / "f.txt").write_text("two")
        for name in ("Zeta", "grp/gamma", "_archive", "has.dot", "desk", "ext"):
            w.project(name)
        (w.projects / "a-file").write_text("")
        w.session("desk")
        w.session("ext", remote=True)
        now = time.time()
        for n, (proj, state, ts) in enumerate(
            (
                ("alpha", "idle", now),
                ("alpha", "waiting", now),
                ("dirty", "working", now),
                ("Zeta", "working", now - HOUR_AGO),
                ("desk", "asleep", now),
            )
        ):
            line = {"project": proj, "state": state, "ts": ts, "cwd": "/"}
            (w.states / f"{n}.json").write_text(json.dumps(line))
        (w.states / "torn.json").write_text('{"project"')

    def test_the_view(self):
        view = self.status()
        listed = ["Zeta", "alpha", "desk", "dirty", "ext", "grp/gamma", "tracked"]
        self.assertEqual(view["projects"], listed)
        self.assertEqual((view["running"], view["login"]), ([], "ok"))
        self.assertEqual((view["desk"], view["extrc"]), (["desk"], ["ext"]))
        self.assertEqual(view["states"], {"alpha": "waiting", "dirty": "working"})
        self.assertEqual(
            view["git"],
            {
                "alpha": {"b": "main", "d": False},
                "dirty": {"b": "main", "d": True},
                "tracked": {"b": "main", "d": True},
            },
        )
        self.assertEqual(view["settings"], {"fork": False, "worktree": False})

    def test_a_live_session_elsewhere_is_named_and_left_alone(self):
        for proj, kind in (("desk", "desk"), ("ext", "extrc")):
            got = self.outcome("/launch", json="1", proj=proj)
            self.assertEqual(got, {"status": "already", "proj": proj, "kind": kind})
        self.assertEqual(self.status()["running"], [])


class Login(unittest.TestCase):
    def test_login_states(self):
        for said, state in (
            ('{"loggedIn": false}', "loggedout"),
            ("not json", "unknown"),
        ):
            with self.subTest(said=said), World(login=said) as world:
                view = spec.Client(world).get("/status").json
                self.assertEqual(view["login"], state)


class Sessions(ContractCase):
    """The launches run together in populate(); each test reads its own outcome."""

    @classmethod
    def populate(cls):
        w = cls.world
        for name in ("plain", "grp/named", "twice", "deskside", "ext"):
            w.project(name)
        (w.project("dies") / ".claude-dies").write_text("boom: no luck\n")
        (w.project("late") / ".claude-late").touch()
        cls.desk = w.session("deskside")
        cls.ext = w.session("ext", remote=True)
        w.project("asks")
        cls.asks = w.session("asks", prompt="explain what --remote-control does")
        (w.project("denied") / ".claude-dies").write_text(
            "Error: 403 unauthorized host proxy.example\n"
        )
        (w.project("talks") / ".claude-says").write_text(
            TALKING_ABOUT_DIALOGS.replace("Resume from summary", "Trust this folder?")
        )
        (w.project("wide") / ".claude-dies").write_text(
            f"fatal: authors-site has no thread {'x' * 60}\n"
        )
        w.project("removed")
        crashed = {"state": "working", "project": "plain", "ts": time.time()}
        (w.states / "crashed.json").write_text(json.dumps(crashed))

        def launch(proj: str, **query: str) -> tuple[dict, float]:
            began = time.monotonic()
            reply = spec.Client(w).get("/launch", proj=proj, **query)
            took = time.monotonic() - began
            return (reply.json if query.get("json") == "1" else reply), took

        with ThreadPoolExecutor(8) as pool:
            jobs = {
                "denied": pool.submit(launch, "denied", json="1"),
                "talks": pool.submit(launch, "talks", json="1"),
                "wide": pool.submit(launch, "wide", json="1"),
                "removed": pool.submit(launch, "removed", json="1"),
                "plain": pool.submit(launch, "plain", json="1"),
                "named": pool.submit(launch, "grp/named", json="1", model="opus"),
                "dies": pool.submit(launch, "dies", json="1"),
                "late": pool.submit(launch, "late", json="1"),
                "page": pool.submit(launch, "twice", json="true"),
                "create": pool.submit(
                    spec.Client(w).get, "/create", proj="made", model="haiku"
                ),
            }
            deadline = time.monotonic() + 15
            while "plain" not in spec.Client(w).get("/status").json["running"]:
                assert time.monotonic() < deadline, "plain never showed as running"
                time.sleep(0.1)
            began = time.monotonic()
            spec.Client(w).get("/version")
            cls.version_took = time.monotonic() - began
            cls.second = launch("plain", json="1")[0]
        cls.got = {name: job.result() for name, job in jobs.items()}

    def argv(self, proj: str) -> list[str]:
        return (self.world.projects / proj / ".claude-argv").read_text().splitlines()

    def test_launched(self):
        got, _ = self.got["plain"]
        self.assertEqual(got, {"status": "launched", "proj": "plain"})
        self.assertLessEqual({"plain", "grp/named"}, set(self.status()["running"]))
        argv = self.argv("plain")
        self.assertEqual(argv[argv.index("--model") + 1], self.status()["model"])
        self.assertTrue(argv[argv.index("--remote-control") + 1].endswith("/plain"))

    def test_sessions_do_not_inherit_the_servers_settings(self):
        # an ./install.sh run in a session would take them for the caller's own choice
        shown = subprocess.run(
            [self.world.tmux, "show-environment", "-g"],
            env=self.world.env,
            capture_output=True,
            text=True,
            check=True,
        ).stdout
        self.assertIn("HOME=", shown)
        self.assertNotIn("RC_", shown)

    def test_the_model_asked_for_is_the_one_started(self):
        self.assertEqual(self.got["named"][0]["status"], "launched")
        argv = self.argv("grp/named")
        self.assertEqual(argv[argv.index("--model") + 1], "claude-opus-5-6")

    def test_a_second_launch_starts_nothing(self):
        want = {"status": "already", "proj": "plain", "kind": "tmux"}
        self.assertEqual(self.second, want)
        got = self.outcome("/launch", json="1", proj="plain", model="opus")
        self.assertTrue(got.pop("note"))
        self.assertEqual(got, want)

    def test_other_requests_are_answered_during_a_launch(self):
        self.assertLess(self.version_took, 1)

    def test_a_session_that_dies_is_a_failure_with_a_reason(self):
        got, _ = self.got["dies"]
        self.assertEqual((got["status"], got["proj"]), ("failed", "dies"))
        self.assertNotIn("dies", self.status()["running"])

    def test_the_line_it_died_with_is_kept_beside_the_guess(self):
        got, _ = self.got["denied"]
        self.assertIn("login expired", got["reason"])
        self.assertIn("403 unauthorized host proxy.example", got["reason"])

    def test_a_line_wider_than_the_pane_is_read_from_its_start(self):
        # and a name that holds a login word is not a login problem
        reason = self.got["wide"][0]["reason"]
        self.assertTrue(reason.startswith("fatal: authors-site has no thread"), reason)

    def test_a_thread_that_shows_a_dialogs_text_is_launched(self):
        self.assertEqual(self.got["talks"][0]["status"], "launched")

    def test_a_launch_forgets_what_a_crashed_session_said(self):
        self.assertNotIn("plain", self.status()["states"])

    def test_a_session_outlives_its_folder_and_can_still_be_stopped(self):
        shutil.rmtree(self.world.projects / "removed")
        self.assertIn("removed", self.status()["running"])
        self.assertEqual(self.client.get("/launch", proj="removed").status, 404)
        said = {"state": "working", "project": "removed", "ts": time.time()}
        (self.world.states / "removed.json").write_text(json.dumps(said))
        self.assertEqual(self.status()["states"]["removed"], "working")
        got = self.outcome("/stop", json="1", proj="removed")
        self.assertEqual(got, {"status": "stopped", "proj": "removed"})
        self.assertNotIn("removed", self.status()["states"])

    def test_a_tmux_session_of_another_shape_is_not_the_launchers(self):
        for name in ("<img src=x>", "a+b+c"):
            tmux = [self.world.tmux, "new-session", "-d", "-s", f"rc-{name}"]
            subprocess.run([*tmux, "sleep 60"], env=self.world.env, check=True)
            proj = name.replace("+", "/")
            self.assertNotIn(proj, self.status()["running"])
            self.assertEqual(self.client.get("/stop", proj=proj).status, 404)

    def test_a_desk_session_whose_prompt_names_remote_control_is_left_alone(self):
        self.assertIn("asks", self.status()["desk"])
        self.assertEqual(self.outcome("/stop", json="1", proj="asks")["status"], "idle")
        self.assertIsNone(self.asks.poll())

    def test_a_session_that_dies_within_the_wait_is_a_failure_too(self):
        got, _ = self.got["late"]
        self.assertEqual((got["status"], got["proj"]), ("failed", "late"))
        self.assertTrue(got["reason"])

    def test_running_is_sorted(self):
        running = self.status()["running"]
        self.assertGreater(len(running), 1)
        self.assertEqual(running, sorted(running))

    def test_only_json_1_gets_json(self):
        page, _ = self.got["page"]
        self.assertEqual(page.headers.get_content_type(), "text/html")
        self.assertIn("twice", self.status()["running"])

    def test_create_makes_and_launches(self):
        want = {"status": "created", "proj": "made", "launch": "launched"}
        self.assertEqual(self.got["create"].json, want)
        made = self.world.projects / "made"
        self.assertTrue((made / ".git").is_dir())
        self.assertEqual((made / "CLAUDE.md").read_text(), "# made\n")
        argv = self.argv("made")
        self.assertEqual(argv[argv.index("--model") + 1], "claude-haiku-5-5")

    def test_an_unknown_model_starts_nothing(self):
        self.world.project("quiet")
        got = self.outcome("/launch", json="1", proj="quiet", model="gpt")
        self.assertEqual(got["status"], "failed")
        self.assertIn("sonnet", got["reason"])
        self.assertNotIn("quiet", self.status()["running"])

    def test_an_unknown_project_is_a_404_in_json(self):
        for path in ("/launch", "/stop"):
            for query in (
                {},
                {"proj": "ghost"},
                {"proj": "ghost", "model": "gpt"},
                {"proj": "../x"},
                {"proj": "grp"},
            ):
                reply = self.client.get(path, **query)
                self.assertEqual(reply.status, 404)
                self.assertEqual(reply.json, {"error": "unknown project"})

    def test_stop_closes_its_own_session_then_finds_none(self):
        for status in ("stopped", "idle"):
            got = self.outcome("/stop", json="1", proj="twice")
            self.assertEqual(got, {"status": status, "proj": "twice"})
        self.assertNotIn("twice", self.status()["running"])

    def test_stop_without_json_is_the_page(self):
        reply = self.client.get("/stop", proj="dies")
        self.assertEqual(reply.headers.get_content_type(), "text/html")

    def test_stop_closes_an_external_session(self):
        self.assertEqual(
            self.outcome("/stop", json="1", proj="ext")["status"], "stopped"
        )
        self.ext.wait(5)

    def test_desk_1_leaves_an_external_session_alone(self):
        got = self.outcome("/stop", json="1", proj="ext", desk="1")
        self.assertEqual(got["status"], "idle")
        self.assertIsNone(self.ext.poll())

    def test_only_desk_1_closes_a_desk_session(self):
        for query in ({}, {"desk": "0"}, {"desk": "true"}):
            got = self.outcome("/stop", json="1", proj="deskside", **query)
            self.assertEqual(got["status"], "idle")
        self.assertIsNone(self.desk.poll())
        got = self.outcome("/stop", json="1", proj="grp/named", desk="1")
        self.assertEqual(got["status"], "idle")
        self.assertIn("grp/named", self.status()["running"])
        got = self.outcome("/stop", json="1", proj="deskside", desk="1")
        self.assertEqual(got["status"], "stopped")
        self.desk.wait(5)


class Projects(ContractCase):
    def test_create_refuses(self):
        for name in ("", "../x", "a/b", ".hidden", "-x", "a b", "grp", "x\n"):
            got = self.outcome("/create", proj=name)
            self.assertEqual((got["status"], got["proj"]), ("badname", name))
        got = self.outcome("/create", proj="fresh", model="gpt")
        self.assertEqual(got["status"], "failed")
        self.assertFalse((self.world.projects / "fresh").exists())

    def test_create_leaves_an_existing_project_alone(self):
        want = {"status": "exists", "proj": "alpha"}
        self.assertEqual(self.outcome("/create", proj="alpha"), want)
        got = self.outcome("/create", proj="alpha", model="opus")
        self.assertTrue(got.pop("note"))
        self.assertEqual(got, want)
        self.assertEqual(self.status()["running"], [])

    def test_roots(self):
        root = self.world.root / "more"
        (root / "delta").mkdir(parents=True)
        (self.world.root / "deep" / "alpha").mkdir(parents=True)
        for path, status in (
            ("", "badpath"),
            ("/", "badpath"),
            ("~", "badpath"),
            (str(self.world.projects), "badpath"),
            (str(root / "nope"), "badpath"),
            (str(self.world.root / "deep" / "alpha"), "collision"),
            (str(root), "added"),
            ("~/more", "exists"),
            (str(root / "delta"), "collision"),
        ):
            with self.subTest(path=path):
                self.assertEqual(self.outcome("/addroot", path=path)["status"], status)
        view = self.status()
        self.assertEqual(view["roots"], {"more": str(root)})
        self.assertIn("more/delta", view["projects"])
        self.assertEqual(self.outcome("/create", proj="more")["status"], "badname")

    def test_settings(self):
        def switch(name: str, **on: str) -> dict:
            self.assertEqual(
                self.outcome("/settings", name=name, **on), {"status": "set"}
            )
            return self.status()["settings"]

        self.assertEqual(switch("fork", on="1"), {"fork": True, "worktree": False})
        self.assertEqual(switch("worktree", on="1"), {"fork": False, "worktree": True})
        self.assertEqual(switch("worktree"), {"fork": True, "worktree": False})
        self.assertEqual(switch("fork", on="true"), {"fork": False, "worktree": False})
        before = self.status()["settings"]
        for name in ("x", "FORK", " fork", ""):
            got = self.outcome("/settings", name=name, on="1")
            self.assertEqual(got["status"], "badname", name)
        self.assertEqual(self.status()["settings"], before)


class Downloads(ContractCase):
    @classmethod
    def populate(cls):
        share = cls.world.share
        (share / "sub").mkdir()
        (share / "sub" / "in.txt").write_text("in")
        (share / "sub" / "deep").mkdir()
        (share / "sub" / "deep" / "f.txt").write_text("deep")
        (share / "big.bin").write_bytes(Uploads.DATA)
        for name in ("a.txt", "a.html", "a.svg", "a.png", "a.pdf", "a.json", "a.zzz"):
            (share / name).write_text(name)
        (share / "é +#?%.txt").write_text("odd")
        (share / "empty.txt").touch()
        (share / "half.bin.rcpart").write_text("x")
        (share / "out").symlink_to(cls.world.config)
        (share / "in").symlink_to(share / "sub")

    def test_a_file(self):
        reply = self.client.get("/files/%C3%A9%20+%23%3F%25.txt")
        self.assertEqual(reply.body, b"odd")
        want = "inline; filename*=UTF-8''%C3%A9%20%2B%23%3F%25.txt"
        self.assertEqual(reply.headers["Content-Disposition"], want)
        self.assertEqual(reply.headers["X-Content-Type-Options"], "nosniff")
        self.assertEqual(self.client.get("/files/empty.txt").body, b"")

    def test_a_large_file_comes_whole_and_range_is_ignored(self):
        self.assertEqual(self.client.get("/files/big.bin").body, Uploads.DATA)
        asked = spec.COOKIE | {"Range": "bytes=0-1"}
        reply = self.client.call("GET", "/files/a.txt", headers=asked)
        self.assertEqual((reply.status, reply.body), (200, b"a.txt"))

    def test_no_file_answer_opens_the_routes_to_other_sites(self):
        asked = {"Origin": "http://example.com"}
        for method, path, headers in (
            ("GET", "/files/a.txt", spec.COOKIE),
            ("GET", "/files", spec.COOKIE),
            ("GET", "/files/nope", spec.COOKIE),
            ("GET", "/files/a.txt", {}),
            ("HEAD", "/files/a.txt", spec.COOKIE),
            ("DELETE", "/files/nope", spec.COOKIE),
            ("PUT", "/files/nope/x", spec.COOKIE),
        ):
            reply = self.client.raw(method, path, b"x", headers | asked)
            allowed = [h for h in reply.headers if h.lower().startswith("access-c")]
            self.assertEqual(allowed, [], (method, path))

    def test_every_folder_page_sets_the_cookie_and_slashes_are_ignored(self):
        for path in ("/files/sub", "/files/sub/", "/files/sub/deep"):
            reply = self.client.call("GET", path, headers={}, token=TOKEN)
            got = spec.cookie_parts(reply.headers["Set-Cookie"])
            self.assertEqual(got, SET_COOKIE, path)
        bare = self.client.get("/files/sub").body
        self.assertEqual(self.client.get("/files/sub/").body, bare)
        self.assertEqual(self.client.get("/files/a.txt/").body, b"a.txt")

    def test_every_link_in_a_nested_listing_works(self):
        for folder in ("/files", "/files/sub", "/files/sub/deep"):
            page = self.client.get(folder).body
            links = spec.links(page)
            self.assertTrue(links, folder)
            for link in links:
                self.assertEqual(self.client.get(link).status, 200, link)

    def test_types_and_the_sandbox(self):
        sandbox = "sandbox allow-scripts"
        for name, kind, policy in (
            ("a.txt", "text/plain", None),
            ("a.html", "text/html", sandbox),
            ("a.svg", "image/svg+xml", sandbox),
            ("a.png", "image/png", None),
            ("a.pdf", "application/pdf", None),
            ("a.json", "application/json", None),
            ("a.zzz", "application/octet-stream", None),
        ):
            headers = self.client.get(f"/files/{name}").headers
            got = headers.get_content_type(), headers["Content-Security-Policy"]
            self.assertEqual((name, *got), (name, kind, policy))

    def test_a_folder_lists_what_can_be_reached(self):
        for path in ("/files", "/files/"):
            page = self.client.raw("GET", path).body
            links = {unquote(link).rstrip("/") for link in spec.links(page)}
            want = {"a.txt", "sub", "in", "empty.txt", "\u00e9 +#?%.txt"}
            self.assertLessEqual({f"/files/{name}" for name in want}, links)
            self.assertEqual([x for x in links if "rcpart" in x or "/out" in x], [])
        self.assertIn(b'"/files/sub/in.txt"', self.client.get("/files/sub").body)
        self.assertEqual(self.client.get("/files/in/in.txt").body, b"in")

    def test_nothing_outside_the_share_exists(self):
        for path in (
            "nope",
            "../config/token",
            "%2e%2e/config/token",
            "sub/../../config/token",
            "out/token",
            "out",
            "a%00.txt",
        ):
            with self.subTest(path=path):
                for method in ("GET", "DELETE", "PUT"):
                    body = b"x" if method == "PUT" else None
                    reply = self.client.call(method, f"/files/{path}", body)
                    if method == "GET":
                        self.assertEqual(reply.status, 404)
                    elif (method, path) != ("PUT", "nope"):
                        self.assertEqual(reply.json, {"error": "bad target"})
                        self.assertEqual(reply.status, 403)
        self.assertEqual((self.world.config / "token").read_text().strip(), TOKEN)

    def test_a_dot_dot_that_stays_inside_is_fine(self):
        self.assertEqual(self.client.get("/files/sub/../a.txt").body, b"a.txt")

    def test_delete(self):
        gone = self.world.share / "gone.txt"
        gone.write_text("x")
        for status in (200, 403):
            self.assertEqual(
                self.client.call("DELETE", "/files/gone.txt").status, status
            )
        self.assertFalse(gone.exists())
        for path in ("/files/sub", "/files/."):
            self.assertEqual(self.client.call("DELETE", path).status, 403)
        self.assertTrue((self.world.share / "sub" / "in.txt").exists())


class Uploads(ContractCase):
    DATA = bytes(range(256)) * 1000

    @classmethod
    def populate(cls):
        (cls.world.share / "sub").mkdir()

    def put(self, name: str, body: bytes, uid: str = "", **headers: int) -> spec.Reply:
        extra = {f"X-Rc-{k.title()}": str(v) for k, v in headers.items()}
        if uid:
            extra["X-Rc-Id"] = uid
        return self.client.call("PUT", f"/files/{name}", body, spec.COOKIE | extra)

    def have(self, name: str, uid: str = "") -> int:
        headers = spec.COOKIE | ({"X-Rc-Id": uid} if uid else {})
        reply = self.client.call("HEAD", f"/files/{name}", headers=headers)
        self.assertEqual(reply.status, 200)
        return int(reply.headers["X-Rc-Have"])

    def test_whole(self):
        for body in (b"first", b"second"):
            got = self.put("sub/w%20.txt", body).json
            self.assertEqual(got, {"ok": True, "done": True, "name": "w .txt"})
            self.assertEqual((self.world.share / "sub" / "w .txt").read_bytes(), body)

    def test_in_slices(self):
        target = self.world.share / "s.bin"
        target.write_text("old")
        self.assertEqual(self.have("s.bin", "id1"), 0)
        got = self.put("s.bin", b"abc", "id1", total=5).json
        self.assertEqual(got, {"ok": True, "done": False, "have": 3})
        self.assertEqual(target.read_text(), "old")
        self.assertEqual([self.have("s.bin", u) for u in ("id1", "id2", "")], [3, 0, 0])
        self.assertTrue(self.put("s.bin", b"de", "id1", offset=3, total=5).json["done"])
        self.assertEqual(target.read_bytes(), b"abcde")
        self.assertEqual(self.have("s.bin", "id1"), 5)
        target.write_text("changed")
        self.assertEqual(self.have("s.bin", "id1"), 0)

    def test_the_total_may_be_left_out_of_the_last_slice(self):
        self.put("t.bin", b"abc", "i", total=5)
        self.assertTrue(self.put("t.bin", b"de", "i", offset=3).json["done"])
        self.assertEqual((self.world.share / "t.bin").read_bytes(), b"abcde")

    def test_resending_the_last_slice_after_a_lost_reply(self):
        self.put("r.bin", b"abc", "i", total=5)
        again = self.put("r.bin", b"", "i", offset=3, total=3)
        self.assertEqual(again.json, {"ok": True, "done": True, "name": "r.bin"})
        refused = self.put("r.bin", b"", "i", offset=3, total=2)
        self.assertEqual((refused.status, refused.json["error"]), (400, "bad total"))

    def test_a_gap_says_how_much_is_held(self):
        self.put("g.bin", b"abc", "i", total=9)
        reply = self.put("g.bin", b"x", "i", offset=5, total=9)
        self.assertEqual((reply.status, reply.json["have"]), (409, 3))

    def test_head_answers_for_a_path_nothing_can_be_stored_at(self):
        for name in ("../x", "out/token", "sub", "no/such/x"):
            self.assertEqual(self.have(name), 0, name)

    def test_an_earlier_offset_overwrites(self):
        self.put("o.bin", b"abcd", "i", total=6)
        self.assertEqual(
            self.put("o.bin", b"X", "i", offset=1, total=6).json["have"], 2
        )
        self.put("o.bin", b"cdef", "i", offset=2, total=6)
        self.assertEqual((self.world.share / "o.bin").read_bytes(), b"aXcdef")

    def test_a_dropped_upload_resumes(self):
        sent = self.DATA[:150_000]
        conn = self.world.connect()
        headers = spec.COOKIE | {"X-Rc-Id": "d", "X-Rc-Total": str(len(self.DATA))}
        headers["Content-Length"] = str(len(self.DATA))
        conn.request("PUT", "/files/d.bin", None, headers)
        conn.send(sent)
        conn.close()
        deadline = time.monotonic() + 5
        have = last = -1
        while time.monotonic() < deadline and (have <= 0 or have != last):
            time.sleep(0.3)
            have, last = self.have("d.bin", "d"), have
        self.assertTrue(0 < have <= len(sent), have)
        self.assertFalse((self.world.share / "d.bin").exists())
        rest = self.put(
            "d.bin", self.DATA[have:], "d", offset=have, total=len(self.DATA)
        )
        self.assertTrue(rest.json["done"])
        self.assertEqual((self.world.share / "d.bin").read_bytes(), self.DATA)

    def test_refusals_say_why_and_close(self):
        for path, headers, status, error in (
            ("sub", {}, 403, "bad target"),
            (".", {}, 403, "bad target"),
            ("no/x", {}, 404, "no such folder"),
            ("x", {"X-Rc-Offset": "-1"}, 400, "bad offset"),
            ("x", {"X-Rc-Offset": "²"}, 400, "bad offset"),
            ("x", {"X-Rc-Total": "x"}, 400, "bad total"),
            ("x", {"X-Rc-Total": "0"}, 400, "bad total"),
            ("x", {"X-Rc-Offset": "5", "X-Rc-Total": "4"}, 400, "bad total"),
            ("x", {"X-Rc-Offset": "5", "X-Rc-Total": "9"}, 409, "gap"),
        ):
            with self.subTest(path=path, headers=headers):
                sent = {k: v.encode("latin-1") for k, v in headers.items()}
                reply = self.client.call(
                    "PUT", f"/files/{path}", b"x", spec.COOKIE | sent
                )
                self.assertEqual((reply.status, reply.json["error"]), (status, error))
                self.assertEqual(reply.headers["Connection"], "close")
        self.assertEqual(self.put("e", b"").json, {"error": "bad total"})
        self.assertEqual(self.put("x", b"x", offset=5, total=9).json["have"], 0)
        self.assertEqual([p.name for p in self.world.share.glob("x*")], [])

    def test_a_body_with_no_length_is_refused_after_the_folder_check(self):
        for path, status, error in (
            ("c.bin", 411, "length required"),
            ("no/x", 404, "no such folder"),
        ):
            reply = self.client.call("PUT", f"/files/{path}", iter([b"abc"]))
            self.assertEqual((reply.status, reply.json["error"]), (status, error))
            self.assertEqual(reply.headers["Connection"], "close")
        self.assertFalse((self.world.share / "c.bin").exists())

    def test_a_disk_that_refuses_is_not_done(self):
        locked = self.world.share / "locked"
        locked.mkdir()
        locked.chmod(0o555)
        self.addCleanup(locked.chmod, 0o755)
        with contextlib.suppress(OSError):
            (locked / "probe").touch()
            self.skipTest("root can write anywhere")
        got = self.put("locked/x", b"x").json
        self.assertEqual(got, {"ok": True, "done": False, "have": 0})


class WholeDocument(unittest.TestCase):
    def test_both_are_valid(self):
        validate = importlib.import_module("openapi_spec_validator").validate
        for name in ("current", "v1"):
            validate(spec.document(name))

    def test_every_answer_it_lists_was_seen(self):
        """Needs the whole module to have run. Classes go by name, so this one is last."""
        self.assertEqual(spec.documented() - spec.Client.seen, set())
