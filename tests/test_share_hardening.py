"""What a hostile file name, URL, cookie or uploaded page can do to the share and its
launcher: sniffed or scripted uploads, a symlinked temp, a log line forged by a name,
and requests that used to crash a handler. Each case failed on the code before it."""

import contextlib
import io
import os
import socket
import unittest
from unittest import mock

import rc_config
import rc_sessions
import rc_share
from tests._harness import TOKEN, ServerCase

CSP = "sandbox allow-scripts"


class UploadedFileHeaders(ServerCase):
    def _get(self, name: str, body: bytes):
        self.req("PUT", f"/files/{name}", body=body)
        return self.req("GET", f"/files/{name}")[1]

    def test_every_file_is_served_unsniffed(self):
        for name in ("a.txt", "a.html", "a.svg", "a.bin"):
            self.assertEqual(
                self._get(name, b"x")["x-content-type-options"], "nosniff", name
            )

    def test_pages_a_browser_can_run_are_sandboxed(self):
        for name in (
            "a.html",
            "a.htm",
            "a.xhtml",
            "a.svg",
            "a.xml",
            "a.xht",
            "a.svgz",
            "a.xsl",
        ):
            self.assertEqual(
                self._get(name, b"<b>x</b>")["content-security-policy"], CSP, name
            )
        self.assertNotIn("content-security-policy", self._get("a.txt", b"x"))

    def test_pages_do_not_leak_their_url_in_a_referer(self):
        for path in ("/", "/files"):
            self.assertEqual(
                self.req("GET", path)[1]["referrer-policy"], "no-referrer", path
            )

    def test_the_files_page_drops_the_token_from_its_address(self):
        page = self.req("GET", "/files")[2].decode()
        self.assertIn("history.replaceState", page)


class HostileInput(ServerCase):
    def test_a_symlink_in_the_temp_slot_is_refused(self):
        outside = os.path.join(os.path.dirname(self.share), "outside.txt")
        open(outside, "w").write("keep")
        self.addCleanup(os.unlink, outside)
        import rc_share

        _, tmp = rc_share.part_paths("/s.bin", "1-1")
        os.symlink(outside, tmp)
        status, _, _ = self.req(
            "PUT", "/files/s.bin", body=b"overwritten", headers={"X-Rc-Id": "1-1"}
        )
        self.assertEqual(status, 403)
        self.assertEqual(open(outside).read(), "keep")

    def test_the_temp_is_opened_without_following_a_symlink(self):
        import rc_share

        outside = os.path.join(os.path.dirname(self.share), "o2.txt")
        open(outside, "w").write("keep")
        self.addCleanup(os.unlink, outside)
        tmp = os.path.join(self.share, "t.rcpart")
        os.symlink(outside, tmp)  # as if it appeared after part_paths() looked
        with self.assertRaises(OSError):
            rc_share.open_temp(tmp)
        self.assertEqual(open(outside).read(), "keep")

    def test_a_semicolon_is_part_of_the_name(self):
        self.req("PUT", "/files/a;b.bin", body=b"x")
        self.assertTrue(os.path.exists(os.path.join(self.share, "a;b.bin")))

    def test_a_broken_cookie_beside_the_token_still_signs_in(self):
        h = {"Cookie": f'junk="; rc_token={TOKEN}'}
        self.assertEqual(self.req("GET", "/status", headers=h, cookie=False)[0], 200)

    def test_a_non_ascii_token_is_refused_not_a_crash(self):
        self.assertEqual(self.req("GET", "/status?token=%C3%A9", cookie=False)[0], 403)
        h = {"Cookie": "rc_token=\u00e9".encode("latin-1").decode("latin-1")}
        self.assertEqual(self.req("GET", "/status", headers=h, cookie=False)[0], 403)

    def test_a_refused_head_sends_no_body(self):
        with socket.create_connection(("127.0.0.1", self.port), timeout=2) as s:
            s.sendall(b"HEAD /files HTTP/1.1\r\nHost: x\r\n\r\n")
            data = b""
            while b"\r\n\r\n" not in data:
                data += s.recv(4096)
            s.settimeout(0.5)
            with contextlib.suppress(TimeoutError):
                data += s.recv(4096)
        self.assertTrue(data.startswith(b"HTTP/1.1 403"), data)
        self.assertEqual(data.split(b"\r\n\r\n", 1)[1], b"")

    def test_a_failed_create_or_addroot_is_an_answer_not_a_crash(self):
        with mock.patch.object(rc_sessions, "create", side_effect=OSError("no room")):
            _, _, body = self.req("GET", "/create?proj=x&json=1")
        self.assertIn(b'"failed"', body)
        with mock.patch.object(rc_config, "add_root", side_effect=ValueError("nul")):
            _, _, body = self.req("GET", "/addroot?path=x")
        self.assertIn(b'"failed"', body)


class Names(unittest.TestCase):
    def test_a_trailing_newline_is_not_a_project_name(self):
        self.assertIsNone(rc_config.NAME_RE.match("proj\n"))
        self.assertTrue(rc_config.NAME_RE.match("proj"))
        for bad in ("\nproj", "../x", "-x", "_x", ".x"):
            self.assertIsNone(rc_config.NAME_RE.search(bad), bad)

    def test_a_name_cannot_forge_a_log_line(self):
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            rc_config.log_event("create", "a\n2026 MT  launch x", "ok")
        self.assertEqual(out.getvalue().count("\n"), 1)
        self.assertIn("\\x0a", out.getvalue())
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            rc_config.log_event("create", "a\u0085b\u009bc", "ok")
        self.assertNotRegex(out.getvalue(), "[\u0080-\u009f]")


class ShortFile(ServerCase):
    def test_a_file_shorter_than_promised_closes_the_connection(self):
        self.req("PUT", "/files/a.txt", body=b"hello")
        ask = (
            f"GET /files/a.txt HTTP/1.1\r\nHost: x\r\nCookie: rc_token={TOKEN}\r\n\r\n"
        )
        with mock.patch.object(rc_share, "send_exact", return_value=False):
            with socket.create_connection(("127.0.0.1", self.port), timeout=2) as s:
                s.sendall(ask.encode())
                data = b""
                while chunk := s.recv(4096):  # b"" only once the server closes
                    data += chunk
        self.assertIn(b"Content-Length: 5", data)


class SendExact(unittest.TestCase):
    def test_sends_the_promised_length_whatever_the_file_does(self):
        for have, promised, sent, whole in (
            (10, 10, 10, True),
            (15, 10, 10, True),  # the file grew after its size was taken
            (4, 10, 4, False),  # the file shrank: the caller must close the connection
        ):
            with self.subTest(have=have):
                out = io.BytesIO()
                got = rc_share.send_exact(io.BytesIO(b"x" * have), out, promised)
                self.assertEqual((len(out.getvalue()), got), (sent, whole))
