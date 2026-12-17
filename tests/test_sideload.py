"""android/sideload.sh against a stub adb: a failed install must fail the script and must
not start the app, which would be the previous build passing as the new one."""

import os
import shutil
import stat
import subprocess
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).resolve().parent.parent / "android" / "sideload.sh"
ADB = """#!/bin/sh
echo "adb $*" >> "$CALLS"
case "$1" in
  install) echo "$INSTALL_SAYS"; exit "$INSTALL_EXIT" ;;
  shell) [ "$2" = dumpsys ] && echo "    versionName=abc1234" ;;
esac
exit 0
"""


@unittest.skipUnless(shutil.which("bash"), "bash not installed")
class SideloadTest(unittest.TestCase):
    def _run(self, says: str, code: int) -> tuple[int, str, str]:
        d = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, d, True)
        adb = d / "adb"
        adb.write_text(ADB)
        adb.chmod(adb.stat().st_mode | stat.S_IXUSR)
        (d / "app.apk").write_bytes(b"x")
        env = {
            **os.environ,
            "PATH": f"{d}:{os.environ['PATH']}",
            "CALLS": str(d / "calls"),
            "INSTALL_SAYS": says,
            "INSTALL_EXIT": str(code),
        }
        run = subprocess.run(
            ["bash", str(SCRIPT), "--local", str(d / "app.apk")],
            capture_output=True,
            text=True,
            env=env,
        )
        return run.returncode, run.stdout, (d / "calls").read_text()

    def test_a_failed_install_fails_the_script_and_starts_nothing(self):
        code, out, calls = self._run("Failure [INSTALL_FAILED_INSUFFICIENT_STORAGE]", 1)
        self.assertNotEqual(code, 0)
        self.assertIn("install failed", out)
        self.assertNotIn("am start", calls)

    def test_a_good_install_names_the_build_and_starts_the_app(self):
        code, out, calls = self._run("Success", 0)
        self.assertEqual(code, 0, out)
        self.assertIn("versionName=abc1234", out)
        self.assertIn("am start", calls)
