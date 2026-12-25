"""The launcher's tmux calls against a real tmux on a private socket: the mocked world
accepts any -t string, so only a real server can show that a target resolves."""

import os
import shutil
import sys
import tempfile
import time
import unittest
import unittest.mock
from pathlib import Path

import rc_config
import rc_sessions
import rc_tmux
from tests import _harness as h


@unittest.skipUnless(shutil.which("tmux"), "tmux not installed")
class TestRealTmux(unittest.TestCase):
    def setUp(self):
        h.restore_globals(self)
        # short path: a tmux socket has to fit in sun_path (104 bytes on macOS)
        self.dir = Path(tempfile.mkdtemp(prefix="rct-", dir="/tmp"))
        self.addCleanup(shutil.rmtree, self.dir, ignore_errors=True)
        env = unittest.mock.patch.dict(
            os.environ, {"TMUX_TMPDIR": str(self.dir), "HOME": str(self.dir)}
        )
        env.start()
        self.addCleanup(env.stop)
        os.environ.pop("TMUX", None)
        self.addCleanup(rc_tmux.tmux, "kill-server")
        (self.dir / "alpha").mkdir()
        rc_config.PARENT = str(self.dir)
        rc_config.log_event = lambda *a: None

    def _start(self, sess: str, script: str) -> None:
        path = self.dir / f"{sess}.py"
        path.write_text(script)
        new = rc_tmux.tmux(
            "new-session", "-d", "-s", sess, f"exec {sys.executable} {path}"
        )
        self.assertEqual(new.returncode, 0, new.stderr)
        self._wait(lambda: (self.dir / f"{sess}.ready").exists())

    def _wait(self, done) -> None:
        deadline = time.monotonic() + 10
        while not done():
            self.assertLess(time.monotonic(), deadline, "timed out")
            time.sleep(0.05)

    def test_the_tmux_server_gets_none_of_the_launchers_settings(self):
        # every later session inherits them, and an install.sh run in one takes them for
        # what the user asked for
        with unittest.mock.patch.dict(os.environ, {"RC_LAUNCHER_PORT": "9999"}):
            ready = str(self.dir / "rc-alpha.ready")
            self._start(
                "rc-alpha", f"import time; open({ready!r}, 'w'); time.sleep(30)"
            )
            shown = rc_tmux.tmux("show-environment", "-g").stdout
        self.assertIn("HOME=", shown)
        self.assertNotIn("RC_", shown)

    def test_stop_delivers_two_interrupts(self):
        log = self.dir / "ints"
        self._start(
            "rc-alpha",
            f"""
import signal, sys, time
from pathlib import Path
n = 0
def interrupted(*_):
    global n
    n += 1
    Path({str(log)!r}).write_text(str(n))
    if n == 2:
        sys.exit(0)
signal.signal(signal.SIGINT, interrupted)
Path({str(self.dir / "rc-alpha.ready")!r}).touch()
while True:
    time.sleep(0.1)
""",
        )
        self.assertTrue(rc_tmux.graceful_stop("rc-alpha", wait=5.0))
        self.assertEqual(log.read_text(), "2")

    def test_prompt_is_read_and_answered(self):
        got = self.dir / "answer"
        self._start(
            "rc-alpha",
            f"""
import sys, time
from pathlib import Path
print("Resume from summary", flush=True)
Path({str(self.dir / "rc-alpha.ready")!r}).touch()
Path({str(got)!r}).write_text(sys.stdin.readline())
time.sleep(30)
""",
        )
        time.sleep(0.3)  # let the pane draw
        self.assertEqual(rc_sessions._settle_prompt("rc-alpha", "alpha"), "")
        self._wait(lambda: got.exists())

    def test_startup_death_reports_its_reason(self):
        cmd = ["sh", "-c", "sleep 1; echo please trust this folder; exit 1"]
        self.assertEqual(
            rc_sessions._spawn("rc-alpha", "alpha", cmd, []),
            "untrusted dir; it said: please trust this folder",
        )

    def test_a_command_that_exits_at_once_leaves_its_reason(self):
        # on a fast machine it was gone before the next tmux call could ask for its pane
        tmux = rc_tmux.tmux

        def later(*args):
            time.sleep(0.3)
            return tmux(*args)

        cmd = ["sh", "-c", "echo boom; exit 1"]
        with unittest.mock.patch.object(rc_tmux, "tmux", later):
            self.assertEqual(rc_sessions._spawn("rc-alpha", "alpha", cmd, []), "boom")

    def test_dead_launch_is_not_covered_by_a_longer_named_sibling(self):
        self.assertEqual(
            rc_tmux.tmux(
                "new-session", "-d", "-s", "rc-alpha-sub", "sleep 30"
            ).returncode,
            0,
        )
        self.assertNotEqual(rc_sessions._spawn("rc-alpha", "alpha", ["true"], []), "")
        self.assertTrue(rc_tmux.has_session("rc-alpha-sub"))
