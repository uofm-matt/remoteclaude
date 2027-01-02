"""Request framing the launcher's handler stands on: a target that parses, numeric headers
that are numbers, and one boundary so an unexpected error is an answer and a log line
instead of a dropped connection. Nothing here knows a route."""

import contextlib
import socket
import socketserver
import sys
import traceback
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import urlsplit

import rc_config as cfg

MAX_DIGITS = 18  # 10**18 - 1 fits in a signed 64-bit offset; 19 digits can overflow one


def uint(raw: str | None, default: int) -> int | None:
    """An optional non-negative-int header: the default when absent, None when present but
    invalid, so the caller can refuse it. ASCII digits only: str.isdigit() also accepts
    characters such as a superscript two, which int() then raises on."""
    if raw is None:
        return default
    ok = raw.isascii() and raw.isdigit() and len(raw) <= MAX_DIGITS
    return int(raw) if ok else None


def own_origin(headers) -> bool:
    """False when a browser says that a page of another origin asked. SameSite=Strict lets
    one on another port of the same host send the cookie. A client that sends neither header
    (curl) has no cookie of the user's to misuse."""
    if (site := headers.get("Sec-Fetch-Site")) is not None:
        return site in ("same-origin", "none")
    origin = headers.get("Origin")
    return origin is None or urlsplit(origin).netloc == headers.get("Host")


class SafeHandler(BaseHTTPRequestHandler):
    """BaseHTTPRequestHandler with the two failure modes closed that need no token to reach."""

    def parse_request(self) -> bool:
        if not super().parse_request():
            return False
        try:
            urlsplit(self.path)  # every verb splits the target; an unclosed '[' raises
        except ValueError:
            self.send_error(400)
            return False
        self._received = True
        return True

    def handle_expect_100(self) -> bool:
        go_on = super().handle_expect_100()
        self._answered = (
            False  # "100 Continue" went out, and the answer itself is still due
        )
        return go_on

    def flush_headers(self) -> None:
        self._answered = True  # bytes are on the wire; send_response alone only buffers
        super().flush_headers()

    def handle_one_request(self) -> None:
        """The per-request isolation boundary. A reply that has not reached the wire becomes
        a 500; one that has cannot be repaired, so the connection just ends. The reply goes
        first and the logging after, each guarded, so a full disk under the log cannot turn
        the 500 back into a dropped connection."""
        self._answered = self._received = False
        try:
            super().handle_one_request()
        except Exception as e:  # noqa: BLE001 - the named boundary
            self.close_connection = True
            if not self._received and isinstance(e, OSError):
                return  # the client left before a whole request arrived: none has failed
            answered = self._answered
            if not answered:
                self._headers_buffer = []  # drop a status line a handler queued, then died
                with contextlib.suppress(OSError):
                    self.send_error(500)
            if answered and isinstance(e, ConnectionError):
                return  # the client hung up mid-reply: its doing, nothing to report
            with contextlib.suppress(OSError):
                traceback.print_exc()
                cfg.log_event("http", self._where(), f"500 {type(e).__name__}")

    def _where(self) -> str:
        """Verb and path for the audit line: never the query or an absolute-form target's
        userinfo, either of which can carry the token."""
        path = urlsplit(
            getattr(self, "path", "?")
        ).path  # parse_request proved it splits
        return f"{getattr(self, 'command', '?')} {path}"


class Server(ThreadingHTTPServer):
    # the default queue holds 5 connections, fewer than one page load and a few polls open
    request_queue_size = 128

    def server_bind(self):
        # No Nagle: _send writes headers and body separately, and the body waited ~41 ms for
        # the client's delayed ACK on a reused connection. Set on the listener, which every
        # connection inherits: the stdlib's disable_nagle_algorithm sets it per connection,
        # and macOS refuses that once the client has hung up.
        self.socket.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, True)
        # not HTTPServer's own, which asks DNS for this machine's name and waits for the answer
        socketserver.TCPServer.server_bind(self)
        self.server_name = str(self.server_address[0])
        self.server_port = self.server_address[1]

    def handle_error(self, request, client_address):
        # a client RST / dropped connection mid-request is normal on a lossy link (Starlink):
        # keep it out of the error log (which never rotates). Only real errors get a traceback.
        if not isinstance(sys.exc_info()[1], (ConnectionError, BrokenPipeError)):
            super().handle_error(request, client_address)
