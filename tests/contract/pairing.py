"""The rules of /pairing that the document's schemas cannot say. test_v1 runs them."""

import hashlib
import json
import os
import secrets
import ssl
import unittest
from datetime import UTC, datetime, timedelta

from tests.contract import spec
from tests.contract.google import ANDROID, OWNER, WEB, b64
from tests.contract.world import DEVICE_TOKEN, OTHER_DEVICE_TOKEN, World

LIFE = timedelta(days=90)
HERE = "127.0.0.0/24"
ELSEWHERE = "10.9.9.0/24"


def new_token() -> str:
    return "rcd_" + b64(secrets.token_bytes(32))


def google_on(world: World, home: str = HERE) -> None:
    settings = {"web_client": WEB, "android_client": ANDROID, "email": OWNER}
    (world.config / "google.json").write_text(
        json.dumps(settings | {"home": [home], "not_home": []})
    )


class PairingRules:
    """Mixed into a V1Case, so each test has its client and world."""

    def setUp(self) -> None:
        self.world.set_devices(DEVICE_TOKEN, OTHER_DEVICE_TOKEN)
        google_on(self.world)

    def start(self, token: str) -> spec.Reply:
        return self.client.call("GET", "/pairing", token=token)

    def nonce(self, token: str, challenge: str) -> str:
        shown = ssl.PEM_cert_to_DER_cert((self.world.root / "cert.pem").read_text())
        cert, tok = (hashlib.sha256(x).hexdigest() for x in (shown, token.encode()))
        return b64(hashlib.sha256(f"{cert}\n{challenge}\n{tok}".encode()).digest())

    def finish(self, token: str, **changed: object) -> spec.Reply:
        """The whole sign-in. changed goes into Google's answer."""
        challenge = self.start(token).json["challenge"]
        signed = self.world.google.sign(self.nonce(token, challenge), **changed)
        return self.send(token, challenge, signed)

    def send(self, token: str, challenge: str, signed: str) -> spec.Reply:
        body = {"challenge": challenge, "id_token": signed, "name": "phone"}
        return self.post("/pairing", body, token=token)

    def works(self, token: str) -> bool:
        return self.client.raw("GET", "/api/v1/status", token=token).status == 200

    def test_the_owner_signs_in_and_the_token_works_for_90_days(self):
        token = new_token()
        self.assertFalse(self.works(token))
        self.assertEqual(self.start(token).json["google_client_id"], WEB)
        self.assertFalse(self.works(token))
        self.assertEqual(self.finish(token).status, 204)
        ends = self.client.call("GET", "/status", token=token).json["token_expires_at"]
        left = datetime.fromisoformat(ends) - datetime.now(UTC)
        self.assertLess(abs(left - LIFE), timedelta(minutes=1))

    def test_a_token_older_than_90_days_has_ended(self):
        kept = json.loads(self.world.device_file.read_text())
        for age, live in ((LIFE - timedelta(minutes=5), True), (LIFE, False)):
            made = datetime.now(UTC) - age
            kept["devices"][0]["created"] = made.strftime("%Y-%m-%dT%H:%M:%SZ")
            self.world.device_file.write_text(json.dumps(kept))
            self.assertEqual(self.works(DEVICE_TOKEN), live, age)

    def test_a_new_token_opens_nothing_else(self):
        token = new_token()
        for method, path, status in sorted(spec.documented("v1")):
            if status != 401 or (method, path) in (
                ("GET", "/pairing"),
                ("POST", "/pairing"),
            ):
                continue
            with self.subTest(method=method, path=path):
                body = b"{}" if method in ("POST", "PUT") else None
                reply = self.client.call(method, path, body, token=token)
                self.problem(reply, 401)

    def test_a_token_that_is_not_32_random_bytes_is_a_401(self):
        for token in ("rcd_short", new_token() + "x", new_token()[4:]):
            self.problem(self.start(token), 401)

    def test_a_sign_in_that_is_not_the_owners_for_this_token_is_a_403(self):
        token, other = new_token(), new_token()
        for name, changed in (
            ("someone else", {"sub": "2", "email": "someone@gmail.com"}),
            ("an address nobody checked", {"email_verified": False}),
            ("another server", {"aud": ANDROID}),
            ("another app", {"azp": "x.apps.googleusercontent.com"}),
            ("another issuer", {"iss": "https://example.com"}),
            ("another nonce", {"nonce": "x"}),
        ):
            with self.subTest(name):
                self.problem(self.finish(token, **changed), 403)
        challenge = self.start(token).json["challenge"]
        signed = self.world.google.sign(self.nonce(token, challenge))
        with self.subTest("passed on to another token"):
            self.problem(self.send(other, challenge, signed), 403)
        with self.subTest("changed after it was signed"):
            head, body, signature = signed.split(".")
            flipped = ("B" if signature[0] == "A" else "A") + signature[1:]
            self.problem(self.send(token, challenge, f"{head}.{body}.{flipped}"), 403)
        self.assertFalse(self.works(token) or self.works(other))

    def test_the_first_sign_in_fixes_the_account(self):
        self.assertEqual(self.finish(new_token()).status, 204)
        self.problem(self.finish(new_token(), sub="2"), 403)
        self.assertEqual(self.finish(new_token(), email="new@gmail.com").status, 204)

    def test_a_challenge_this_server_did_not_make_is_a_409(self):
        token = new_token()
        real = self.start(token).json["challenge"]
        for challenge in (
            "x",
            b64(bytes(40)),
            real[:-1],
            real[:20] + ("B" if real[20] == "A" else "A") + real[21:],
        ):
            signed = self.world.google.sign(self.nonce(token, challenge))
            self.problem(self.send(token, challenge, signed), 409)

    def test_away_from_home_no_phone_pairs_and_a_paired_one_does_not_notice(self):
        token, paired = new_token(), new_token()
        self.assertEqual(self.finish(paired).status, 204)
        challenge = self.start(token).json["challenge"]
        signed = self.world.google.sign(self.nonce(token, challenge))
        google_on(self.world, ELSEWHERE)
        self.problem(self.start(token), 403)
        self.problem(self.send(token, challenge, signed), 403)
        self.assertEqual(self.send(paired, challenge, signed).status, 204)
        self.assertTrue(self.works(paired))

    def test_an_ended_token_never_comes_back(self):
        token, other = new_token(), new_token()
        self.assertEqual(self.finish(token).status, 204)
        self.assertEqual(self.finish(other).status, 204)
        reply = self.client.call("DELETE", "/pairing", token=token)
        self.assertEqual(reply.status, 204)
        self.assertFalse(self.works(token))
        self.assertTrue(self.works(other))
        self.problem(self.finish(token), 409)
        self.assertFalse(self.works(token))

    def test_without_google_only_a_token_that_works_is_told_so(self):
        (self.world.config / "google.json").unlink()
        body = {"challenge": "x", "id_token": "x", "name": "x"}
        for token, status in ((new_token(), 401), (DEVICE_TOKEN, 404)):
            self.problem(self.start(token), status)
            self.problem(self.post("/pairing", body, token=token), status)

    def test_what_does_not_fit_is_a_400(self):
        good = {"challenge": "x", "id_token": "x", "name": "x"}
        for change in (
            {"name": ""},
            {"name": "x" * 101},
            {"name": "a\x1b[2Kb"},
            {"name": 1},
            {"challenge": ""},
            {"challenge": "x" * 201},
            {"id_token": ""},
            {"id_token": "x" * 8193},
            {"more": 1},
        ):
            with self.subTest(change):
                self.problem(self.post("/pairing", good | change), 400)
        for left_out in good:
            body = {k: v for k, v in good.items() if k != left_out}
            self.problem(self.post("/pairing", body), 400)
        self.assertEqual(self.post("/pairing", good | {"name": "é" * 100}).status, 204)

    @unittest.skipIf(os.geteuid() == 0, "root can write anywhere")
    def test_a_disk_that_refuses_is_a_507_and_changes_nothing(self):
        token = new_token()
        challenge = self.start(token).json["challenge"]
        signed = self.world.google.sign(self.nonce(token, challenge))
        self.world.config.chmod(0o555)
        self.addCleanup(self.world.config.chmod, 0o755)
        self.problem(self.send(token, challenge, signed), 507)
        self.problem(self.client.call("DELETE", "/pairing"), 507)
        self.assertFalse(self.works(token))
        self.assertTrue(self.works(DEVICE_TOKEN))


class GoogleAwayRules:
    """A world of its own, because the server keeps the keys it has fetched."""

    def test_a_computer_that_cannot_reach_google_says_so(self):
        google_on(self.world)
        self.world.google.up = False
        self.problem(self.client.call("GET", "/pairing", token=new_token()), 409)
        self.assertEqual(self.client.get("/status").status, 200)
