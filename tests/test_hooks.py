"""rc_state_hook.py (writes turn-state files from Claude Code hook events) and rc_status.py
(reads them for the shell prompt / --list) — importable now that both are behind a __name__
guard. STATE_DIR is redirected to a tmp dir and restored per test."""

import http.client
import io
import json
import os
import shutil
import ssl
import subprocess
import sys
import tempfile
import time
import unittest
import threading
import http.server
import urllib.error
from contextlib import redirect_stdout
from datetime import UTC, datetime, timedelta
from email.message import Message
from pathlib import Path
from types import SimpleNamespace
from unittest import mock

import rc_claude
import rc_healthcheck
import rc_state
import rc_state_hook
import rc_status

from tests._harness import keep, proc


class HookTest(unittest.TestCase):
    def setUp(self):
        self.tmp = Path(tempfile.mkdtemp())
        self._orig = (rc_state_hook.STATE_DIR, rc_status.STATE_DIR)
        rc_state_hook.STATE_DIR = self.tmp
        rc_status.STATE_DIR = self.tmp

    def tearDown(self):
        rc_state_hook.STATE_DIR, rc_status.STATE_DIR = self._orig
        shutil.rmtree(self.tmp, ignore_errors=True)

    def _hook(self, payload):
        old = sys.stdin
        sys.stdin = io.StringIO(json.dumps(payload))
        try:
            rc_state_hook.main()
        finally:
            sys.stdin = old

    def _status(self, *argv):
        buf, old = io.StringIO(), sys.argv
        sys.argv = ["rc_status.py", *argv]
        try:
            with redirect_stdout(buf):
                rc_status.main()
        finally:
            sys.argv = old
        return buf.getvalue()

    def test_hook_maps_events_to_state_and_cleans_up(self):
        self._hook(
            {
                "hook_event_name": "UserPromptSubmit",
                "session_id": "s1",
                "cwd": "/tmp/proj",
                "project": "proj",
            }
        )
        f = self.tmp / "s1.json"
        self.assertEqual(json.loads(f.read_text())["state"], "working")
        self._hook(
            {
                "hook_event_name": "Notification",
                "session_id": "s1",
                "cwd": "/tmp/proj",
                "project": "proj",
                "message": "Claude needs your permission to use Bash",
            }
        )
        # blocked turn -> waiting
        self.assertEqual(json.loads(f.read_text())["state"], "waiting")
        self._hook(
            {
                "hook_event_name": "Notification",
                "session_id": "s1",
                "cwd": "/tmp/proj",
                "project": "proj",
                "message": "Claude is waiting for your input",
            }
        )
        # idle ping is NOT waiting
        self.assertEqual(json.loads(f.read_text())["state"], "idle")
        for ev in ("Stop", "SubagentStop", "SessionStart"):
            self._hook(
                {
                    "hook_event_name": ev,
                    "session_id": "s1",
                    "cwd": "/tmp/proj",
                    "project": "proj",
                }
            )
            # each must map to a real RANK state — a renamed/typo'd value would drop the
            # session out of every badge and --list silently (the drift rc_state exists for)
            self.assertEqual(json.loads(f.read_text())["state"], "idle", ev)
        self._hook({"hook_event_name": "SessionEnd", "session_id": "s1"})
        self.assertFalse(f.exists())  # SessionEnd removes the file

    def test_a_subagent_or_compact_does_not_end_the_turn(self):
        def fire(ev, **extra):
            self._hook(
                {"hook_event_name": ev, "session_id": "s2", "cwd": "/p", **extra}
            )
            return json.loads((self.tmp / "s2.json").read_text())["state"]

        self.assertEqual(fire("UserPromptSubmit"), "working")
        self.assertEqual(fire("SubagentStop"), "working")  # the turn is still going
        self.assertEqual(fire("SessionStart", source="compact"), "working")
        self.assertEqual(fire("SessionStart", source="startup"), "idle")
        self.assertEqual(fire("SubagentStop"), "idle")  # and it never starts one

    def test_hook_command_and_settings_merge_are_single_sourced(self):
        # BOTH the command string and the settings.json merge/removal live once in
        # rc_state_hook; the scripts only call its CLI, so uninstall can't drift from install
        # and neither embeds the JSON merge Python any more.
        cmd = rc_state_hook.hook_command("/r")
        self.assertEqual(
            cmd, '[ -n "$RC_REMOTE" ] && python3 /r/rc_state_hook.py; true'
        )
        buf = io.StringIO()
        with redirect_stdout(buf):
            rc_state_hook.cli(["--hook-command", "/r"])
        self.assertEqual(buf.getvalue().strip(), cmd)
        root = Path(rc_state_hook.__file__).parent
        for script, flag in (
            ("install.sh", "--install-hook"),
            ("uninstall.sh", "--remove-hook"),
        ):
            text = (root / script).read_text()
            self.assertIn(flag, text, script)  # calls the CLI, doesn't embed the logic
            self.assertNotIn(
                "rc_state_hook.py; true", text, script
            )  # no embedded command
            self.assertNotIn('setdefault("hooks"', text, script)  # no embedded merge
            self.assertNotIn(
                "json.load", text, script
            )  # no embedded settings.json parse

    def test_install_and_remove_hook_roundtrip(self):
        # the settings.json merge, now unit-testable (install.sh had zero coverage of it):
        # registers on all six events idempotently, removes cleanly, preserves other hooks.
        keep(self, (rc_state_hook, "SETTINGS"))
        d = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, d, True)
        rc_state_hook.SETTINGS = os.path.join(d, "settings.json")
        Path(rc_state_hook.SETTINGS).write_text(
            json.dumps(
                {
                    "hooks": {
                        "Stop": [{"hooks": [{"type": "command", "command": "other"}]}]
                    }
                }
            )
        )
        cmd = rc_state_hook.hook_command("/r")
        rc_state_hook.install_hook("/r")
        s = json.loads(Path(rc_state_hook.SETTINGS).read_text())
        six = {
            "UserPromptSubmit",
            "Notification",
            "Stop",
            "SubagentStop",
            "SessionStart",
            "SessionEnd",
        }
        self.assertEqual(
            set(rc_state_hook.EVENTS), six
        )  # the exact set, so a drop is caught
        self.assertEqual(set(s["hooks"]), six)  # all six registered
        mine = lambda st, ev: any(
            h["command"] == cmd for e in st["hooks"].get(ev, []) for h in e["hooks"]
        )
        self.assertTrue(all(mine(s, ev) for ev in rc_state_hook.EVENTS))
        total = sum(len(v) for v in s["hooks"].values())
        rc_state_hook.install_hook("/r")  # idempotent — no growth
        s2 = json.loads(Path(rc_state_hook.SETTINGS).read_text())
        self.assertEqual(sum(len(v) for v in s2["hooks"].values()), total)
        # drive it through the CLI too (what the scripts call), then via cli --remove-hook
        with redirect_stdout(io.StringIO()):
            rc_state_hook.cli(["--remove-hook"])
        s3 = json.loads(Path(rc_state_hook.SETTINGS).read_text())
        self.assertFalse(any(mine(s3, ev) for ev in rc_state_hook.EVENTS))  # ours gone
        self.assertIn("other", json.dumps(s3))  # the unrelated hook preserved
        with redirect_stdout(io.StringIO()):
            rc_state_hook.cli(["--install-hook", "/r"])  # cli install path
        self.assertTrue(
            mine(json.loads(Path(rc_state_hook.SETTINGS).read_text()), "Stop")
        )
        os.remove(rc_state_hook.SETTINGS)
        self.assertIn("no ", rc_state_hook.remove_hook())  # no-settings-file branch

    def test_a_hook_of_the_users_own_in_the_same_entry_stays(self):
        keep(self, (rc_state_hook, "SETTINGS"))
        d = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, d, True)
        settings = Path(d, "settings.json")
        rc_state_hook.SETTINGS = str(settings)
        own = {"type": "command", "command": "say done"}
        ours = {"type": "command", "command": rc_state_hook.hook_command("/r")}
        settings.write_text(
            json.dumps({"hooks": {"Stop": [{"matcher": "", "hooks": [own, ours]}]}})
        )
        rc_state_hook.remove_hook()
        self.assertEqual(
            json.loads(settings.read_text()),
            {"hooks": {"Stop": [{"matcher": "", "hooks": [own]}]}},
        )

    def test_a_command_that_only_names_the_script_is_the_users(self):
        keep(self, (rc_state_hook, "SETTINGS"))
        settings = self.tmp / "settings.json"
        rc_state_hook.SETTINGS = str(settings)
        own = [
            "~/bin/my_rc_state_hook.py --notify",
            "afplay done.aiff; python3 /old/rc_state_hook.py",
            "tail -1 ~/logs/rc_state_hook.py.log",
            '[ -n "$RC_REMOTE" ] && python3 /r/my_rc_state_hook.py; true',
        ]
        entry = [{"type": "command", "command": c} for c in own]
        hooks = {"Stop": [{"hooks": [*entry, {"type": "prompt", "command": None}]}]}
        settings.write_text(json.dumps({"hooks": hooks}))
        rc_state_hook.install_hook("/r")
        rc_state_hook.remove_hook()
        self.assertEqual(json.loads(settings.read_text()), {"hooks": hooks})

    def test_settings_that_cannot_be_written_stay_as_they_were(self):
        keep(self, (rc_state_hook, "SETTINGS"))
        real = self.tmp / "dotfiles.json"
        real.write_text('{"model": "opus"}')
        real.chmod(0o600)
        link = self.tmp / "settings.json"
        link.symlink_to(real)
        rc_state_hook.SETTINGS = str(link)
        with (
            mock.patch.object(os, "replace", side_effect=OSError("disk full")),
            self.assertRaises(OSError),
        ):
            rc_state_hook.install_hook("/r")
        self.assertEqual(real.read_text(), '{"model": "opus"}')
        self.assertEqual({p.name for p in self.tmp.iterdir()}, {real.name, link.name})
        rc_state_hook.install_hook("/r")
        self.assertTrue(link.is_symlink())
        self.assertEqual(json.loads(real.read_text())["model"], "opus")
        self.assertEqual(real.stat().st_mode & 0o777, 0o600)

    def test_the_hook_runs_from_a_folder_with_a_space(self):
        repo = self.tmp / "my 'rc'"
        repo.mkdir()
        (repo / "rc_state_hook.py").write_text("print('ran')")
        env = {"PATH": os.environ["PATH"], "RC_REMOTE": "rc-x"}
        out = subprocess.run(
            ["sh", "-c", rc_state_hook.hook_command(str(repo))],
            capture_output=True,
            text=True,
            env=env,
        )
        self.assertEqual((out.stdout, out.stderr), ("ran\n", ""))

    def test_hook_merge_tolerates_bad_and_unrelated_settings(self):
        # robustness the panel flagged: empty/malformed settings.json, and a non-list value
        # on a real event or an unrelated one, must not crash install/uninstall or touch
        # other hooks.
        keep(self, (rc_state_hook, "SETTINGS"))
        d = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, d, True)
        rc_state_hook.SETTINGS = os.path.join(d, "settings.json")
        cmd = rc_state_hook.hook_command("/r")

        def mine(st, ev):
            return any(
                h["command"] == cmd for e in st["hooks"].get(ev, []) for h in e["hooks"]
            )

        # a 0-byte file is "empty", not a crash
        Path(rc_state_hook.SETTINGS).write_text("")
        rc_state_hook.install_hook("/r")
        s = json.loads(Path(rc_state_hook.SETTINGS).read_text())
        self.assertEqual(set(s["hooks"]), set(rc_state_hook.EVENTS))
        # corrupt one of the SIX events (non-list) and add a non-list unrelated event: remove
        # must skip the corrupt real event (isinstance guard, else a TypeError aborts) and
        # never visit the unrelated one (EVENTS-only iteration).
        s["hooks"]["Stop"] = "not-a-list"
        s["hooks"]["WeirdEvent"] = "not-a-list"
        Path(rc_state_hook.SETTINGS).write_text(json.dumps(s))
        rc_state_hook.remove_hook()  # must not raise
        s2 = json.loads(Path(rc_state_hook.SETTINGS).read_text())
        self.assertFalse(
            any(
                mine(s2, ev)
                for ev in rc_state_hook.EVENTS
                if isinstance(s2["hooks"].get(ev), list)
            )
        )  # our hook gone from every well-formed event
        self.assertEqual(
            s2["hooks"].get("Stop"), "not-a-list"
        )  # corrupt real event skipped
        self.assertEqual(
            s2["hooks"].get("WeirdEvent"), "not-a-list"
        )  # unrelated untouched
        # malformed JSON: leave it and fail, so uninstall.sh can say the hook is still there
        Path(rc_state_hook.SETTINGS).write_text("{bad json")
        with self.assertRaises(ValueError):
            rc_state_hook.remove_hook()
        self.assertEqual(Path(rc_state_hook.SETTINGS).read_text(), "{bad json")

    def test_unknown_event_fails_loud(self):
        # an event the vocabulary lacks used to paint "working"; it must crash instead
        with self.assertRaises(KeyError):
            self._hook({"hook_event_name": "SomethingNew", "session_id": "s9"})

    def test_status_list_shows_live_session(self):
        (self.tmp / "s1.json").write_text(
            json.dumps(
                {
                    "state": "working",
                    "project": "proj",
                    "cwd": "/tmp/proj",
                    "session_id": "s1",
                    "ts": time.time(),
                }
            )
        )
        out = self._status("--list")
        self.assertIn("proj", out)
        self.assertIn("working", out)

    def test_status_prompt_tag_when_tree_shares(self):
        here = Path(tempfile.mkdtemp()).resolve()
        self.addCleanup(shutil.rmtree, here, True)
        (self.tmp / "s1.json").write_text(
            json.dumps(
                {
                    "state": "working",
                    "project": "p",
                    "cwd": str(here),
                    "session_id": "s1",
                    "ts": time.time(),
                }
            )
        )
        # RPROMPT glyph for a live turn here
        self.assertIn("rc:working", self._status(str(here)))

    def test_status_ignores_stale(self):
        (self.tmp / "s1.json").write_text(
            json.dumps(
                {
                    "state": "working",
                    "project": "old",
                    "cwd": "/tmp/x",
                    "session_id": "s1",
                    "ts": time.time() - rc_state.STATE_TTL - 60,
                }
            )
        )
        self.assertNotIn("old", self._status("--list"))

    def test_status_skips_corrupt_state_file(self):
        # corrupt -> skipped, RPROMPT must not crash
        (self.tmp / "bad.json").write_text("{not json")
        (self.tmp / "s1.json").write_text(
            json.dumps(
                {
                    "state": "working",
                    "project": "p",
                    "cwd": "/tmp/p",
                    "session_id": "s1",
                    "ts": time.time(),
                }
            )
        )
        out = self._status("--list")
        self.assertIn("p", out)  # the good file still lists
        self.assertNotIn("bad", out)  # corrupt file skipped cleanly, no traceback


class HealthcheckTest(unittest.TestCase):
    def setUp(self):
        keep(self, (rc_healthcheck.subprocess, "run"))

    def _claude(self, stdout):
        rc_healthcheck.subprocess.run = lambda *a, **k: proc(stdout=stdout)

    def test_auth_status_maps_claude_status(self):
        # the shared probe both the launcher badge and the watchdog now use
        self._claude('{"loggedIn": true, "email": "me@x"}')
        self.assertEqual(rc_claude.auth_status(), ("ok", "me@x"))
        self._claude('{"loggedIn": true, "email": null}')
        self.assertEqual(rc_claude.auth_status(), ("ok", ""))
        self._claude('{"loggedIn": false}')
        self.assertEqual(rc_claude.auth_status(), ("loggedout", ""))
        self._claude("not json")
        # JSONDecodeError -> unknown
        self.assertEqual(rc_claude.auth_status()[0], "unknown")
        for odd in ("[]", '"x"', "null", "3"):  # valid JSON that is not an object
            self._claude(odd)
            self.assertEqual(rc_claude.auth_status()[0], "unknown", odd)

    def test_valid_states_skips_a_file_of_the_wrong_shape(self):
        d = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, d)
        good = {"project": "p", "state": "idle", "ts": time.time()}
        for i, text in enumerate(
            [
                "[]",
                '"s"',
                "null",
                '{"state": "idle", "ts": "never"}',
                '{"state": "idle", "ts": null}',
                '{"state": ["idle"], "ts": 1}',
                '{"state": "idle", "ts": Infinity}',
                '{"state": "idle", "ts": ' + "9" * 400 + "}",
                '{"state": "idle", "ts": ' + "9" * 5000 + "}",
                json.dumps(good),
            ]
        ):
            (d / f"{i}.json").write_text(text)
        (d / "bytes.json").write_bytes(b"\xff\xfe")
        self.assertEqual(rc_state.valid_states(d), [good])

    def test_notify_uses_desktop_path(self):
        keep(self, (rc_healthcheck.platform, "system"))
        calls = []
        rc_healthcheck.subprocess.run = lambda *a, **k: (
            calls.append(a[0]) or SimpleNamespace(returncode=1, stderr="boom")
        )
        rc_healthcheck.platform.system = lambda: "Darwin"
        with redirect_stdout(io.StringIO()) as out:
            rc_healthcheck.notify("title", "msg")
        self.assertEqual(calls[0][0], "osascript")
        self.assertEqual(calls[0][-2:], ["title", "msg"])  # data, not script text
        self.assertIn("notification failed: boom", out.getvalue())

    @unittest.skipUnless(shutil.which("osascript"), "AppleScript is macOS only")
    def test_notify_script_runs_with_quotes_in_the_text(self):
        # the real interpreter, with the banner swapped for a return so nothing displays
        lines = [
            ln.replace("display notification m with title t", 'return t & "|" & m')
            for ln in rc_healthcheck._APPLESCRIPT
        ]
        script = [part for ln in lines for part in ("-e", ln)]
        title, msg = 'it\'s "RC"', "run `claude /login` — don't"
        out = subprocess.run(
            ["osascript", *script, title, msg], capture_output=True, text=True
        )
        self.assertEqual(out.stdout.rstrip("\n"), f"{title}|{msg}", out.stderr)
        real = [part for ln in rc_healthcheck._APPLESCRIPT for part in ("-e", ln)]
        with tempfile.TemporaryDirectory() as d:
            compiled = subprocess.run(
                ["osacompile", *real, "-o", f"{d}/n.scpt"], capture_output=True
            )
        self.assertEqual(compiled.returncode, 0, compiled.stderr)

    def test_notify_linux_desktop_and_phone_push(self):
        keep(
            self,
            (rc_healthcheck.platform, "system"),
            (rc_healthcheck.shutil, "which"),
            (rc_healthcheck, "NOTIFY_URL"),
            (rc_healthcheck.urllib.request, "urlopen"),
        )
        calls, pushed = [], []
        rc_healthcheck.platform.system = lambda: "Linux"
        rc_healthcheck.shutil.which = lambda n: "/usr/bin/notify-send"
        rc_healthcheck.subprocess.run = lambda *a, **k: calls.append(a[0])
        rc_healthcheck.NOTIFY_URL = "http://ntfy.example/rc"
        rc_healthcheck.urllib.request.urlopen = lambda req, timeout=None: pushed.append(
            req.full_url
        )
        rc_healthcheck.notify("t", "m")
        self.assertTrue(any("notify-send" in c for c in calls))  # Linux desktop path
        # the ntfy/webhook phone push fired
        self.assertIn("http://ntfy.example/rc", pushed)

    def test_a_push_that_cannot_be_sent_is_logged_and_the_watchdog_goes_on(self):
        keep(
            self,
            (rc_healthcheck.platform, "system"),
            (rc_healthcheck.shutil, "which"),
            (rc_healthcheck, "NOTIFY_URL"),
            (rc_healthcheck.urllib.request, "urlopen"),
        )
        rc_healthcheck.platform.system = lambda: "Linux"
        rc_healthcheck.shutil.which = lambda n: None

        def refuse(req, timeout=None):
            raise http.client.RemoteDisconnected("gone")

        def silent(req, timeout=None):
            raise TimeoutError  # which has no text of its own

        for url, opener, said in (
            (
                "ntfy.sh/topic",
                rc_healthcheck.urllib.request.urlopen,
                "unknown url type",
            ),
            ("http://ntfy.example/rc", refuse, "gone"),
            ("http://ntfy.example/rc", silent, "TimeoutError"),
        ):
            rc_healthcheck.NOTIFY_URL = url
            rc_healthcheck.urllib.request.urlopen = opener
            with redirect_stdout(io.StringIO()) as out:
                rc_healthcheck.notify("t", "m")
            self.assertRegex(out.getvalue(), f"phone push failed: .*{said}")

    def test_one_slow_login_check_is_no_problem_and_two_are(self):
        keep(
            self,
            (rc_healthcheck, "notify"),
            (rc_healthcheck, "check_disk"),
            (rc_healthcheck, "check_launcher"),
            (rc_healthcheck, "check_login"),
            (rc_healthcheck, "auth_status"),
        )
        rc_healthcheck.check_disk = lambda: None
        rc_healthcheck.check_launcher = lambda: "testbuild"
        rc_healthcheck.check_login = lambda now: None
        notes = []
        rc_healthcheck.notify = lambda title, msg: notes.append(title)
        slow, good = ("unknown", "timed out"), ("ok", "me@x")
        for answers, alerts in (([slow, good], 0), ([slow, slow], 1)):
            notes.clear()
            rc_healthcheck.auth_status = lambda timeout, a=iter(answers): next(a)
            with redirect_stdout(io.StringIO()):
                rc_healthcheck.main()
            self.assertEqual(len(notes), alerts, answers)

    def test_main_notifies_only_on_login_problem(self):
        # isolate the login path from the disk/liveness probes main() now also runs, so this
        # test asserts only the auth notification it names (else it hits real disk + network)
        keep(
            self,
            (rc_healthcheck, "notify"),
            (rc_healthcheck, "check_disk"),
            (rc_healthcheck, "check_launcher"),
            (rc_healthcheck, "check_login"),
        )
        rc_healthcheck.check_disk = lambda: None
        rc_healthcheck.check_launcher = lambda: "testbuild"
        looked = []
        rc_healthcheck.check_login = looked.append
        notes = []
        rc_healthcheck.notify = lambda title, msg: notes.append((title, msg))
        self._claude('{"loggedIn": false}')  # logged out -> alert
        with redirect_stdout(io.StringIO()):
            rc_healthcheck.main()
        # a login problem fires exactly one notification
        self.assertEqual(len(notes), 1)
        self._claude('{"loggedIn": true, "email": "me@x"}')  # healthy -> stay quiet
        with redirect_stdout(io.StringIO()):
            rc_healthcheck.main()
        self.assertEqual(len(notes), 1)  # no new notification on the healthy run
        self.assertEqual([now.tzinfo for now in looked], [rc_claude.MT] * 2)

    TEN = datetime(2027, 2, 1, 10, 10, tzinfo=rc_claude.MT)

    def _login(self, answer, token="rcd_x"):
        """A computer that is signed in, where the HTTPS server gives this answer."""
        keep(
            self,
            (rc_healthcheck, "CONFIG"),
            (rc_healthcheck, "notify"),
            (rc_healthcheck.ssl, "create_default_context"),
            (rc_healthcheck.urllib.request, "build_opener"),
        )
        config = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, config)
        (config / "login-token").write_bytes(
            f"{token}\n".encode(errors="surrogateescape")
        )
        rc_healthcheck.CONFIG = str(config)
        self.asked, notes = [], []
        ours = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)

        def trust(cafile):
            self.assertEqual(cafile, str(config / "tls" / "ca.pem"))
            return ours

        def opener(proxy, https, *more):
            self.handlers = more
            self.assertEqual(proxy.proxies, {})
            self.assertIs(https._context, ours)
            return SimpleNamespace(open=ask)

        def ask(req, timeout):
            self.asked.append((req.full_url, req.get_header("Authorization")))
            if isinstance(answer, Exception):
                raise answer
            return io.BytesIO(answer)

        rc_healthcheck.ssl.create_default_context = trust
        rc_healthcheck.urllib.request.build_opener = opener
        rc_healthcheck.notify = lambda title, msg: notes.append(msg)
        return config, notes

    def _said(self, answer, now=TEN, **kw):
        _, notes = self._login(answer, **kw)
        rc_healthcheck.check_login(now)
        return " ".join(notes)

    def _ends(self, day, hour=0):
        ends = (self.TEN + timedelta(days=day)).replace(hour=hour).astimezone(UTC)
        return json.dumps({"token_expires_at": f"{ends:%Y-%m-%dT%H:%M:%SZ}"}).encode()

    def test_the_login_token_follows_no_redirect(self):
        real = rc_healthcheck.urllib.request.build_opener
        self._said(self._ends(30))
        elsewhere = []

        class Redirects(http.server.BaseHTTPRequestHandler):
            def do_GET(self):
                elsewhere.append(self.path)
                self.send_response(302 if self.path == "/" else 200)
                self.send_header("Location", "/there")
                self.end_headers()

            def log_message(self, *args):
                pass

        server = http.server.HTTPServer(("127.0.0.1", 0), Redirects)
        self.addCleanup(server.server_close)
        self.addCleanup(server.shutdown)
        threading.Thread(target=server.serve_forever, daemon=True).start()
        with self.assertRaises(urllib.error.HTTPError):
            real(*self.handlers).open(f"http://127.0.0.1:{server.server_port}/")
        self.assertEqual(elsewhere, ["/"])

    def test_the_login_of_this_computer_is_mentioned_before_it_ends(self):
        days = [n for n in range(1, 91) if self._said(self._ends(n))]
        self.assertEqual(days, [1, 2, 3, 7, 14, 30])
        self.assertIn("ends in 30 days", self._said(self._ends(30)))
        self.assertIn("ends today", self._said(self._ends(0, hour=23)))
        # the hour of the day does not make tomorrow into today
        for hour in (0, 8, 23):
            self.assertIn("ends tomorrow", self._said(self._ends(1, hour)))
        self.assertEqual(
            self.asked, [("https://127.0.0.1:8788/api/v1/status", "Bearer rcd_x")]
        )

    def test_a_login_that_has_ended_is_mentioned(self):
        gone = urllib.error.HTTPError("u", 401, "", Message(), None)
        self.addCleanup(gone.close)
        self.assertIn("has ended", self._said(gone))
        # a file that holds something else is not sent, and not shown
        for token in ("", "rcd_x\nsecond", "rcd_\u2019", "rcd_x\udcff", "other"):
            with self.subTest(ascii(token)):
                said = self._said(self._ends(60), token=token)
                self.assertIn("has ended", said)
                self.assertNotIn("rcd_", said)
                self.assertEqual(self.asked, [])

    def test_an_https_server_that_does_not_answer_is_mentioned(self):
        broken = urllib.error.HTTPError("u", 500, "", Message(), None)
        self.addCleanup(broken.close)
        for answer in (
            urllib.error.URLError("refused"),
            broken,
            b"not json",
            b"{}",
            b"[]",
            b'{"token_expires_at": 5}',
        ):
            with self.subTest(answer):
                self.assertIn("no answer on :8788", self._said(answer))

    def test_a_server_that_comes_back_the_same_day_is_asked_again(self):
        config, notes = self._login(urllib.error.URLError("refused"))
        rc_healthcheck.check_login(self.TEN)
        self.assertRegex(notes[-1], "no answer")
        (config / "login-token").unlink()
        config2, notes = self._login(self._ends(1))
        for f in config.iterdir():  # what the first run left behind
            shutil.copy(f, config2)
        rc_healthcheck.check_login(self.TEN + timedelta(minutes=30))
        self.assertRegex(" ".join(notes), "ends tomorrow")

    def test_a_folder_that_cannot_be_written_still_gets_the_reminder(self):
        config, notes = self._login(self._ends(1))
        config.chmod(0o500)
        self.addCleanup(config.chmod, 0o700)
        with self.assertRaises(PermissionError):  # for the log, after everything else
            rc_healthcheck.check_login(self.TEN)
        self.assertRegex(" ".join(notes), "ends tomorrow")

    def test_the_login_is_looked_at_once_a_day_and_only_where_there_is_one(self):
        config, notes = self._login(self._ends(3))
        midnight = self.TEN.replace(hour=0)
        told = []
        for half_hour in range(48):
            rc_healthcheck.check_login(midnight + timedelta(minutes=30 * half_hour))
            told.append(len(notes))
        self.assertEqual(told, [0] * 20 + [1] * 28)  # at ten, not at midnight
        # a computer that was asleep at ten hears of it when it wakes
        rc_healthcheck.check_login(midnight + timedelta(days=1, hours=21))
        self.assertEqual(len(notes), 2)
        (config / "login-token").unlink()
        rc_healthcheck.check_login(midnight + timedelta(days=2, hours=12))
        self.assertEqual((len(notes), len(self.asked)), (2, 2))

    def test_check_disk_alerts_below_floor_only(self):
        keep(self, (rc_healthcheck, "notify"), (rc_healthcheck.os, "statvfs"))
        notes = []
        rc_healthcheck.notify = lambda t, m: notes.append((t, m))
        # f_bavail * f_frsize / 1024**3 GiB free; MIN_FREE_GB is 5.0
        rc_healthcheck.os.statvfs = lambda p: SimpleNamespace(
            f_frsize=1, f_bavail=1 * 1024**3
        )
        with redirect_stdout(io.StringIO()) as out:
            rc_healthcheck.check_disk()
        self.assertTrue(notes)  # 1 GiB < 5 GiB floor -> alert (per probed path)
        self.assertIn("1.0 GiB free", out.getvalue())  # and the log says so too
        notes.clear()
        rc_healthcheck.os.statvfs = lambda p: SimpleNamespace(
            f_frsize=1, f_bavail=50 * 1024**3
        )
        rc_healthcheck.check_disk()
        self.assertFalse(notes)  # 50 GiB free -> quiet
        # straddle the 5.0 floor so a silent bump (5.0 -> 2.0) can't pass, and pin the < edge
        gib = 1024**3
        notes.clear()
        rc_healthcheck.os.statvfs = lambda p: SimpleNamespace(
            f_frsize=1, f_bavail=int(4.9 * gib)
        )
        rc_healthcheck.check_disk()
        self.assertTrue(notes)  # 4.9 GiB < 5.0 -> alert
        notes.clear()
        rc_healthcheck.os.statvfs = lambda p: SimpleNamespace(
            f_frsize=1, f_bavail=int(5.1 * gib)
        )
        rc_healthcheck.check_disk()
        self.assertFalse(notes)  # 5.1 GiB -> quiet

    def test_check_launcher_returns_version_up_and_alerts_down(self):
        keep(self, (rc_healthcheck, "notify"), (rc_healthcheck, "_open"))
        notes = []
        rc_healthcheck.notify = lambda t, m: notes.append((t, m))

        class _Resp:
            def __enter__(self):
                return self

            def __exit__(self, *a):
                return False

            def read(self):
                return b'{"version": "abc123def456"}'

        rc_healthcheck._open = lambda url, timeout=None: _Resp()
        self.assertEqual(rc_healthcheck.check_launcher(), "abc123def456")
        self.assertFalse(notes)  # 200 -> quiet, returns the stamp

        def _boom(url, timeout=None):
            raise OSError("connection refused")

        rc_healthcheck._open = _boom
        self.assertEqual(rc_healthcheck.check_launcher(), "")  # unreachable -> blank
        self.assertTrue(notes)  # ...and a not-responding alert

        def _truncated(url, timeout=None):
            raise http.client.IncompleteRead(
                b"partial"
            )  # wedged: malformed HTTP, not OSError

        notes.clear()
        rc_healthcheck._open = _truncated
        self.assertEqual(
            rc_healthcheck.check_launcher(), ""
        )  # HTTPException caught, no crash
        self.assertTrue(notes)

        # a wrong service on the port answers 200 with non-dict JSON: must not crash
        class _Bad(_Resp):
            def read(self):
                return b"null"

        notes.clear()
        rc_healthcheck._open = lambda url, timeout=None: _Bad()
        self.assertEqual(rc_healthcheck.check_launcher(), "")  # no AttributeError
        self.assertTrue(notes)  # unexpected response is a liveness alert

    def test_check_disk_survives_a_missing_path(self):
        keep(self, (rc_healthcheck, "notify"), (rc_healthcheck.os, "statvfs"))
        notes = []
        rc_healthcheck.notify = lambda t, m: notes.append((t, m))

        def _missing(p):
            raise OSError("no such path")

        rc_healthcheck.os.statvfs = _missing
        rc_healthcheck.check_disk()  # must not raise
        self.assertFalse(
            notes
        )  # a probe path that can't be stat'd is skipped, not alerted


if __name__ == "__main__":
    unittest.main()
