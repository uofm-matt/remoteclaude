"""Request framing the launcher's handler stands on: a target that parses, numeric headers
that are numbers, and one boundary so an unexpected error is an answer and a log line
instead of a dropped connection. Nothing here knows a route."""

import contextlib
import traceback
from http.server import BaseHTTPRequestHandler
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
