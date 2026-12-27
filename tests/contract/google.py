"""A stand-in for Google: it publishes a key and signs ID tokens with it."""

import base64
import json
import subprocess
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from typing import Self

WEB = "web.apps.googleusercontent.com"
ANDROID = "android.apps.googleusercontent.com"
OWNER = "owner@gmail.com"
HERE = "127.0.0.0/24"


def b64(data: bytes) -> str:
    return base64.urlsafe_b64encode(data).rstrip(b"=").decode()


def openssl(*args: str, stdin: bytes = b"") -> bytes:
    return subprocess.run(
        ["openssl", *args], input=stdin, check=True, capture_output=True
    ).stdout


def settings(home: str = HERE) -> str:
    """google.json for this stand-in, as `rcgo google set` writes it."""
    who = {"web_client": WEB, "android_client": ANDROID, "email": OWNER}
    return json.dumps(who | {"home": [home], "not_home": []})


class FakeGoogle:
    """Use as a context manager. While `up` is false it answers 503. `/sign?NONCE` is the sheet a
    phone would show, with the owner tapping it."""

    def __init__(self, folder: Path) -> None:
        self.up = True
        self._key = folder / "google.key"
        self._server = ThreadingHTTPServer(("127.0.0.1", 0), self._handler())
        self.base = f"http://127.0.0.1:{self._server.server_port}"
        self.url = f"{self.base}/certs"

    def __enter__(self) -> Self:
        threading.Thread(target=self._server.serve_forever, daemon=True).start()
        return self

    def __exit__(self, *_: object) -> None:
        self._server.shutdown()
        self._server.server_close()

    def sign(self, nonce: str, /, **changed: object) -> str:
        """An ID token of the owner's, as a phone gets it."""
        now = int(time.time())
        claims = {
            "iss": "https://accounts.google.com",
            "aud": WEB,
            "azp": ANDROID,
            "sub": "100000000000000000001",
            "email": OWNER,
            "email_verified": True,
            "nonce": nonce,
            "iat": now,
            "exp": now + 3600,
        } | changed
        head = {"alg": "RS256", "kid": "test", "typ": "JWT"}
        signed = ".".join(b64(json.dumps(part).encode()) for part in (head, claims))
        signature = openssl(
            "dgst", "-sha256", "-sign", str(self._made_key()), stdin=signed.encode()
        )
        return f"{signed}.{b64(signature)}"

    def _made_key(self) -> Path:
        if not self._key.exists():
            openssl("genrsa", "-out", str(self._key), "2048")
        return self._key

    def _keys(self) -> bytes:
        shown = openssl("rsa", "-in", str(self._made_key()), "-noout", "-modulus")
        modulus = bytes.fromhex(shown.decode().strip().removeprefix("Modulus="))
        key = {"kid": "test", "kty": "RSA", "alg": "RS256", "use": "sig"}
        return json.dumps({"keys": [key | {"n": b64(modulus), "e": "AQAB"}]}).encode()

    def _handler(self) -> type[BaseHTTPRequestHandler]:
        google = self

        class Handler(BaseHTTPRequestHandler):
            def do_GET(self) -> None:
                path, _, nonce = self.path.partition("?")
                sign = path == "/sign"
                body = google.sign(nonce).encode() if sign else google._keys()
                body = body if google.up else b""
                self.send_response(200 if google.up else 503)
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

            def log_message(self, *_: object) -> None:
                pass

        return Handler
