"""Requests that used to raise out of a handler: the client got a dropped connection and
the log a traceback, two of them without holding the token. Each must now get an answer."""

import contextlib
import errno
import io
import os
import socket
import struct
import tempfile
import threading
import time
import unittest
from http.server import BaseHTTPRequestHandler
from unittest import mock

import rc_config
import rc_git
import rc_http
import rc_launcher
import rc_sessions
from tests._harness import TOKEN, ServerCase, env, restore_globals


def _until(done) -> None:
    """The reply goes out before the server logs it, so wait for the log, briefly."""
    deadline = time.monotonic() + 3
    while not done() and time.monotonic() < deadline:
        time.sleep(0.01)


class RequestBoundary(ServerCase):
    def _raw(self, request: bytes) -> bytes:
        with socket.create_connection(("127.0.0.1", self.port), timeout=3) as s:
            s.sendall(request)
            data = b""
            with contextlib.suppress(TimeoutError):
                while chunk := s.recv(4096):
                    data += chunk
                    if b"\r\n\r\n" in data:
                        break
        return data.split(b"\r\n", 1)[0]

    def test_a_target_that_does_not_parse_is_a_400(self):
        # urlsplit raises on an unclosed IPv6 bracket; no token is needed to send it
        self.assertEqual(
            self._raw(b"GET http://[ HTTP/1.1\r\nHost: x\r\n\r\n"),
            b"HTTP/1.1 400 Bad Request",
        )

    def test_a_request_the_base_parser_refuses_keeps_its_own_answer(self):
        huge = b"GET / HTTP/1.1\r\nX: " + b"a" * 70000 + b"\r\n\r\n"
        self.assertEqual(self._raw(huge).split()[1], b"431")

    def _status_with(self, **patch) -> bytes:
        request = (
            b"GET /status HTTP/1.1\r\nHost: x\r\nCookie: rc_token="
            + TOKEN.encode()
            + b"\r\n\r\n"
        )
        with contextlib.ExitStack() as stack:
            for target, effect in patch.items():
                owner = rc_sessions if target == "status_payload" else rc_config
                stack.enter_context(
                    mock.patch.object(owner, target, side_effect=effect)
                )
            stack.enter_context(contextlib.redirect_stderr(io.StringIO()))
            return self._raw(request)

    def test_a_connection_error_from_the_route_itself_is_still_a_500(self):
        # only a failure after the reply started is the client's hang-up
        for effect in (BrokenPipeError, ConnectionRefusedError):
            self.assertEqual(
                self._status_with(status_payload=effect).split()[1], b"500", effect
            )

    def test_a_log_that_cannot_be_written_does_not_cost_the_500(self):
        status = self._status_with(status_payload=RuntimeError, log_event=OSError)
        self.assertEqual(status.split()[1], b"500")
        self.assertEqual(self.req("GET", "/version")[0], 200)

    def test_a_handler_that_dies_with_headers_only_queued_is_a_clean_500(self):
        def half(self, payload):
            self.send_response(200)
            raise RuntimeError

        with (
            mock.patch.object(rc_launcher.Handler, "_json", half),
            contextlib.redirect_stderr(io.StringIO()),
        ):
            status = self._raw(b"GET /version HTTP/1.1\r\nHost: x\r\n\r\n")
        self.assertEqual(status, b"HTTP/1.1 500 Internal Server Error")

    def test_a_hang_up_mid_reply_is_not_reported(self):
        seen = []
        rc_config.log_event = lambda *a: seen.append(a)

        def cut(self, payload):
            self.send_response(200)
            self.end_headers()
            raise BrokenPipeError

        with mock.patch.object(rc_launcher.Handler, "_json", cut):
            self._raw(b"GET /version HTTP/1.1\r\nHost: x\r\n\r\n")
        self.assertEqual(seen, [])

    def _reset_after(self, request: bytes) -> tuple[list, str]:
        """Send request, read any reply, then drop the connection with a RST; returns what
        the server logged and what it wrote to stderr by the time it let go."""
        seen, err, done = [], io.StringIO(), threading.Event()
        rc_config.log_event = lambda *a: seen.append(a)
        finish = rc_launcher.Handler.finish

        def finished(handler):
            try:
                finish(handler)
            finally:
                done.set()

        with (
            mock.patch.object(rc_launcher.Handler, "finish", finished),
            contextlib.redirect_stderr(err),
        ):
            s = socket.create_connection(("127.0.0.1", self.port), timeout=3)
            if request:
                s.sendall(request)
                s.recv(4096)
            else:
                time.sleep(0.1)  # let the server start waiting for a request
            s.setsockopt(socket.SOL_SOCKET, socket.SO_LINGER, struct.pack("ii", 1, 0))
            s.close()
            self.assertTrue(done.wait(3))
        return seen, err.getvalue()

    def test_a_phone_that_drops_an_idle_connection_is_not_a_failed_request(self):
        # logged as "GET /status 500" with a traceback, though every request was answered;
        # with no request yet, send_error itself then raised for want of a requestline
        for request in (b"GET /version HTTP/1.1\r\nHost: x\r\n\r\n", b""):
            with self.subTest(request=request):
                self.assertEqual(self._reset_after(request), ([], ""))

    def test_a_fault_of_ours_before_the_request_is_parsed_is_still_reported(self):
        seen = []
        rc_config.log_event = lambda *a: seen.append(a)
        parse = BaseHTTPRequestHandler.parse_request

        def broken(handler):
            parse(handler)
            raise RuntimeError

        with (
            mock.patch.object(BaseHTTPRequestHandler, "parse_request", broken),
            contextlib.redirect_stderr(io.StringIO()),
        ):
            status = self._raw(b"GET /version HTTP/1.1\r\nHost: x\r\n\r\n")
            _until(lambda: seen)
        self.assertEqual(status.split()[1], b"500")
        self.assertEqual(seen, [("http", "GET /version", "500 RuntimeError")])

    def test_replies_are_not_held_back_for_the_clients_ack(self):
        # headers and body are two writes; with Nagle on, the second waited about 41 ms for
        # the client's delayed ACK on every reused connection
        seen = []

        def version(handler, payload):
            seen.append(
                handler.connection.getsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY)
            )
            handler._send(200, b"{}")

        with mock.patch.object(rc_launcher.Handler, "_json", version):
            self.req("GET", "/version")
        self.assertTrue(seen[0])

    def test_the_server_listens_without_asking_dns_who_it_is(self):
        with mock.patch.object(socket, "getfqdn", side_effect=AssertionError("asked")):
            rc_http.Server(("127.0.0.1", 0), rc_launcher.Handler).server_close()

    def test_the_audit_line_names_the_path_and_nothing_else(self):
        seen = []
        rc_config.log_event = lambda *a: seen.append(a)
        with (
            mock.patch.object(rc_sessions, "status_payload", side_effect=RuntimeError),
            contextlib.redirect_stderr(io.StringIO()),
        ):
            self.req("GET", "/status?x=secret")
            _until(lambda: seen)
        self.assertEqual(seen[-1], ("http", "GET /status", "500 RuntimeError"))

    def test_a_digit_that_is_not_ascii_is_a_400(self):
        # '\xb2' is SUPERSCRIPT TWO: str.isdigit() accepts it and int() then raises
        for header in (b"Content-Length", b"X-Rc-Offset", b"X-Rc-Total"):
            length = b"" if header == b"Content-Length" else b"Content-Length: 1\r\n"
            status = self._raw(
                b"PUT /files/a.bin HTTP/1.1\r\nHost: x\r\nCookie: rc_token="
                + TOKEN.encode()
                + b"\r\n"
                + length
                + header
                + b": \xb2\r\n\r\nx"
            )
            self.assertIn(status.split()[1], (b"400", b"411"), header)

    def test_a_number_too_long_to_be_a_size_is_a_400(self):
        status, _, _ = self.req(
            "PUT", "/files/a.bin", body=b"x", headers={"X-Rc-Total": "9" * 400}
        )
        self.assertEqual(status, 400)
        status, _, _ = self.req(  # 19 digits is past a signed 64-bit offset
            "PUT", "/files/a.bin", body=b"x", headers={"X-Rc-Total": "9" * 19}
        )
        self.assertEqual(status, 400)

    def test_an_unexpected_error_is_a_500_and_the_server_keeps_answering(self):
        err = io.StringIO()
        with (
            mock.patch.object(rc_sessions, "status_payload", side_effect=RuntimeError),
            contextlib.redirect_stderr(err),
        ):
            status = self._raw(
                b"GET /status HTTP/1.1\r\nHost: x\r\nCookie: rc_token="
                + TOKEN.encode()
                + b"\r\n\r\n"
            )
            _until(lambda: "RuntimeError" in err.getvalue())
        self.assertEqual(status, b"HTTP/1.1 500 Internal Server Error")
        self.assertIn("RuntimeError", err.getvalue())  # the traceback reaches the log
        self.assertEqual(self.req("GET", "/version")[0], 200)


class MissingGit(unittest.TestCase):
    def setUp(self):
        restore_globals(self)
        self.tmp = tempfile.mkdtemp()
        rc_config.PARENT = os.path.join(self.tmp, "projects")
        os.makedirs(rc_config.PARENT)
        rc_config.GIT = os.path.join(self.tmp, "no-such-git")

    def test_create_still_makes_the_project(self):
        self.assertEqual(rc_sessions.create("fresh"), ("created", None))
        self.assertTrue(
            os.path.exists(os.path.join(rc_config.PARENT, "fresh/CLAUDE.md"))
        )

    def test_snapshot_is_skipped_not_raised(self):
        os.makedirs(os.path.join(rc_config.PARENT, "p"))
        env(self, RC_SNAPSHOT="1")
        self.assertIsNone(rc_git.snapshot("p"))

    def test_snapshot_still_raises_when_the_disk_fails(self):
        env(self, RC_SNAPSHOT="1")
        full = OSError(errno.ENOSPC, "No space left on device")
        with (
            mock.patch.object(rc_git, "_git", side_effect=full),
            self.assertRaises(OSError),
        ):
            rc_git.snapshot("p")
