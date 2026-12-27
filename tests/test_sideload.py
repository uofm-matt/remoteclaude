"""android/sideload.sh runs for real with adb, gh and sleep replaced by recorders on PATH. No
phone and no network are touched."""

import os
import shutil
import stat
import subprocess
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).resolve().parent.parent / "android/sideload.sh"
MISMATCH = "Failure [INSTALL_FAILED_UPDATE_INCOMPATIBLE: signatures do not match]"
OLDER = "Failure [INSTALL_FAILED_VERSION_DOWNGRADE: Downgrade detected]"
REFUSED = "Failure [INSTALL_FAILED_USER_RESTRICTED: Install canceled by user]"


@unittest.skipUnless(shutil.which("bash"), "bash not installed")
class SideloadTest(unittest.TestCase):
    def setUp(self):
        self.dir = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.dir, True)
        self.calls = self.dir / "calls"
        self.calls.write_text("")
        self.run_id = self.dir / "run-id"
        self.run_id.write_text("101\n")
        self.gh()
        self.stub("adb", 'case "$1" in install) echo Success ;; esac\n')
        self.stub("sleep", "")

    def stub(self, name: str, body: str) -> None:
        path = self.dir / name
        path.write_text(f'#!/bin/sh\necho "{name} $*" >> "{self.calls}"\n{body}')
        path.chmod(path.stat().st_mode | stat.S_IXUSR)

    def gh(self, first: str = "") -> None:
        self.stub(
            "gh",
            f'''{first}
case "$1 $2" in
  "run list")
    while [ $# -gt 1 ] && [ "$1" != --jq ]; do shift; done
    [ "$1" = --jq ] || exit 1
    printf '[{{"databaseId":999,"event":"pull_request"}},{{"databaseId":%s,"event":"push"}}]' \
      "$(cat "{self.run_id}")" | jq -r "$2" ;;
  "run download") while [ "$1" != -D ]; do shift; done; echo x > "$2/app.apk" ;;
esac
''',
        )

    def ticks(self, script: str) -> None:
        """sleep runs script with $n, how often it was called; the sixth call ends the loop."""
        self.stub(
            "sleep",
            f'''n=$(($(cat "{self.dir}/n" 2>/dev/null || echo 0) + 1)); echo $n > "{self.dir}/n"
{script}
[ $n -lt 6 ] || kill $PPID
''',
        )

    def sideload(self, *args: str) -> subprocess.CompletedProcess:
        env = os.environ | {"PATH": f"{self.dir}:{os.environ['PATH']}"}
        return subprocess.run(
            ["bash", str(SCRIPT), *args], capture_output=True, text=True, env=env
        )

    def called(self, start: str) -> list[str]:
        return [c for c in self.calls.read_text().splitlines() if c.startswith(start)]

    def test_only_builds_of_main_are_installed(self):
        self.ticks("")
        self.sideload("--watch", "1")
        lists = self.called("gh run list")
        self.assertGreater(len(lists), 2)
        self.assertEqual([c for c in lists if "--branch main" not in c], [])

    def test_watch_tries_a_build_again_until_it_is_on_the_phone(self):
        self.ticks(f'[ $n != 1 ] || echo 102 > "{self.run_id}"')
        self.stub(
            "adb",
            f'if [ "$1" = install ] && grep -q 102 "{self.run_id}" '
            f'&& [ "$(cat "{self.dir}/n")" -lt 3 ]; then echo "{REFUSED}"; exit 1; fi\n',
        )
        self.sideload("--watch", "1")
        # the first build, 102 refused twice, 102 installed, and then nothing new
        self.assertEqual(len(self.called("adb install")), 4)

    def test_watch_outlives_a_poll_that_fails(self):
        self.ticks("")
        self.gh(f'[ "$(cat "{self.dir}/n" 2>/dev/null)" != 2 ] || exit 1')
        self.sideload("--watch", "1")
        self.assertEqual((self.dir / "n").read_text(), "6\n")

    def test_build_installs_the_run_it_started(self):
        # GitHub lists the new run only after a while
        self.ticks(f'[ $n != 4 ] || echo 102 > "{self.run_id}"')
        done = self.sideload("--build")
        self.assertEqual(done.returncode, 0, done.stdout)
        self.assertRegex(self.called("gh run download")[0], "download 102 ")
        self.assertRegex(self.called("gh workflow run")[0], "--ref main$")

    def test_build_outlives_a_poll_that_fails(self):
        self.ticks(f'[ $n != 4 ] || echo 102 > "{self.run_id}"')
        self.gh(f'[ "$(cat "{self.dir}/n" 2>/dev/null)" != 2 ] || exit 1')
        self.assertEqual(self.sideload("--build").returncode, 0)

    def test_watch_goes_on_when_the_first_install_is_refused(self):
        self.ticks("")
        self.stub(
            "adb",
            f'[ "$1" != install ] || [ -f "{self.dir}/n" ] || {{ echo "{REFUSED}"; exit 1; }}\n',
        )
        self.sideload("--watch", "1")
        self.assertEqual(len(self.called("adb install")), 2)

    def test_watch_does_not_go_back_to_an_older_build(self):
        # GitHub's list can lag behind for a poll
        self.ticks(f'[ $n != 1 ] || echo 100 > "{self.run_id}"')
        self.sideload("--watch", "1")
        self.assertEqual(len(self.called("adb install")), 1)

    def test_watch_does_not_go_back_when_the_newest_build_failed(self):
        self.ticks(f'[ $n != 1 ] || echo 100 > "{self.run_id}"')
        self.gh('[ "$1 $2" != "run watch" ] || exit 1')
        self.sideload("--watch", "1")
        self.assertEqual(self.called("adb install"), [])

    def test_build_waits_through_a_list_that_lags(self):
        for lag in ("echo 100", "true"):  # an older list, and an empty one
            self.calls.write_text("")
            self.run_id.write_text("101\n")
            (self.dir / "n").unlink(missing_ok=True)
            self.ticks(
                f'case $n in 1) {lag} > "{self.run_id}" ;; '
                f'4) echo 102 > "{self.run_id}" ;; esac'
            )
            self.sideload("--build")
            loads = [c.split()[3] for c in self.called("gh run download")]
            self.assertEqual(loads, ["102"], lag)

    def test_no_folder_to_download_into_is_a_failure(self):
        self.stub("mktemp", "exit 1\n")
        self.assertEqual(self.sideload().returncode, 1)
        self.assertEqual(self.called("gh run download"), [])

    def test_a_build_that_cannot_be_removed_is_still_there(self):
        self.stub(
            "adb",
            f'case "$1" in install) echo "{MISMATCH}"; exit 1 ;; uninstall) exit 1 ;; esac\n',
        )
        done = self.sideload()
        self.assertEqual(done.returncode, 1)
        self.assertIn("still has the previous build", done.stdout)
        self.assertEqual(len(self.called("adb install")), 1)

    def test_an_older_build_does_not_remove_the_app(self):
        # which would take the pairing with it, and leave its token valid on the computer
        self.stub("adb", f'case "$1" in install) echo "{OLDER}"; exit 1 ;; esac\n')
        done = self.sideload()
        self.assertEqual(done.returncode, 1)
        self.assertEqual(self.called("adb uninstall"), [])
        self.assertIn("newer build", done.stdout)

    def test_a_reinstall_counts_only_when_it_worked(self):
        for answer, code, says in (
            ("Success", 0, ">> installed"),
            (REFUSED, 1, "previous build is gone"),
        ):
            # some versions of adb end with 0 whatever happened
            self.stub(
                "adb",
                f'case "$1 $2" in "install -r") echo "{MISMATCH}"; exit 1 ;; '
                f'"install "*) echo "{answer}" ;; esac\n',
            )
            done = self.sideload()
            self.assertEqual(done.returncode, code, done.stdout)
            self.assertIn(says, done.stdout)

    def test_it_says_when_the_old_build_is_gone(self):
        self.stub(
            "adb",
            f'case "$1 $2" in "install -r") echo "{MISMATCH}"; exit 1 ;; '
            f'"install "*) echo "{REFUSED}"; exit 1 ;; esac\n',
        )
        done = self.sideload()
        self.assertNotEqual(done.returncode, 0)
        self.assertIn("previous build is gone", done.stdout)
        self.assertNotIn("still has the previous build", done.stdout)


if __name__ == "__main__":
    unittest.main()
