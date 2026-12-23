"""The launcher page's script, run as the phone runs it: the real rendered page under node
with DOM and fetch stubs (tests/js/launcher_page_driver.cjs)."""

import json
import re
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

import rc_page
from rc_templates import fill

DRIVER = Path(__file__).resolve().parent / "js" / "launcher_page_driver.cjs"
FILLED = {
    "__PROJECTS__": "[]",
    "__RUNNING__": "[]",
    "__STATES__": "{}",
    "__GITSTATES__": "{}",
    "__DESK__": "[]",
    "__EXT__": "[]",
    "__LOGIN__": '"ok"',
    "__SETTINGS__": '{"fork": false, "worktree": false}',
    "__MODEL__": "m",
    "__HOST__": "h",
}


class LauncherPageTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        if not (node := shutil.which("node")):
            raise unittest.SkipTest("node not installed")
        out = fill(rc_page.PAGE, FILLED).decode()
        with tempfile.TemporaryDirectory() as d:
            script = Path(d, "page.js")
            head = re.search(r"<script id=themejs>(.*?)</script>", out, re.S).group(1)
            main = re.search(r"<script>(.*)</script>", out, re.S).group(1)
            script.write_text(head.split("\ntry{applyTheme")[0] + "\n" + main)
            run = subprocess.run(
                [node, DRIVER, script], capture_output=True, text=True, timeout=60
            )
        assert run.returncode == 0, run.stderr
        cls.seen = {d["name"]: d for d in map(json.loads, run.stdout.splitlines())}

    def test_a_reply_without_a_status_is_a_failure_not_a_launch(self):
        v = self.seen["launch_no_status"]
        self.assertFalse(v["running"])
        self.assertIn("unknown project", v["shown"][-1])
        self.assertNotIn("launched", v["shown"][-1])

    def test_a_stop_reply_without_a_status_is_not_reported_closed(self):
        v = self.seen["stop_no_status"]
        self.assertTrue(v["running"])  # still shown live: nothing was closed
        self.assertNotIn("closed", v["shown"][-1])

    def test_an_unchanged_poll_does_not_rebuild_the_rows(self):
        v = self.seen["poll_same"]
        self.assertEqual(v["secondPollRows"], 0)
        self.assertGreater(v["changedPollRows"], 0)

    def test_a_poll_during_a_touch_waits_for_the_finger(self):
        v = self.seen["poll_touch"]
        self.assertEqual(v["during"], 0)
        self.assertGreater(v["afterRelease"], 0)

    def test_a_poll_undoes_a_launch_the_server_does_not_confirm(self):
        v = self.seen["poll_after_action"]
        self.assertTrue(v["optimistic"])
        self.assertFalse(v["afterPoll"])  # the identical /status still reconciles

    def test_a_second_finger_still_down_holds_the_rows_still(self):
        self.assertEqual(self.seen["poll_two_fingers"]["during"], 0)

    def test_settings_names_the_app_build_and_the_launcher_build(self):
        v = self.seen["versions"]
        self.assertEqual(v["app"], "app 35-0b0a070 \u00b7 launcher abc123")
        self.assertEqual(v["web"], "launcher abc123")  # a browser has no app build
