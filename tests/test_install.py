"""install.sh and uninstall.sh run for real against a throwaway HOME, with launchctl,
systemctl, loginctl and tmux replaced by recorders on PATH. Nothing here touches the user's
LaunchAgents, services, tmux server or settings.json."""

import os
import plistlib
import shutil
import stat
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

REPO = Path(__file__).resolve().parent.parent
DARWIN = sys.platform == "darwin"
LAUNCHER_PLIST = "Library/LaunchAgents/com.matt.rc-launcher.plist"
HEALTH_PLIST = "Library/LaunchAgents/com.matt.rc-healthcheck.plist"
HTTPS_PLIST = "Library/LaunchAgents/com.matt.rc-https.plist"
UNIT = ".config/systemd/user/rc-launcher.service"


@unittest.skipUnless(shutil.which("bash"), "bash not installed")
class InstallTest(unittest.TestCase):
    def setUp(self):
        self.home = Path(tempfile.mkdtemp(prefix="rci-", dir="/tmp"))
        self.addCleanup(shutil.rmtree, self.home, True)
        self.bin = self.home / "bin"
        self.bin.mkdir()
        self.calls = self.home / "calls.txt"
        for name in ("launchctl", "systemctl", "loginctl", "tmux", "claude"):
            self._stub(name, f'echo "{name} $*" >> "{self.calls}"\n')
        (self.home / ".local/bin").mkdir(parents=True)
        shutil.copy(self.bin / "claude", self.home / ".local/bin/claude")
        self.env = {
            "HOME": str(self.home),
            "PATH": f"{self.bin}:{os.environ['PATH']}",
            "RC_TMUX_BIN": str(self.bin / "tmux"),
            "RC_PROJECTS_PARENT": str(self.home / "projects"),
        }

    def _stub(self, name: str, body: str) -> None:
        path = self.bin / name
        path.write_text(f"#!/bin/sh\n{body}")
        path.chmod(path.stat().st_mode | stat.S_IXUSR)

    def _run(
        self, script: str, *args: str, **extra: str
    ) -> subprocess.CompletedProcess:
        # a session the launcher started carries RC_* settings that install.sh would keep
        inherited = {k: v for k, v in os.environ.items() if not k.startswith("RC_")}
        env = {**inherited, **self.env, **extra}
        for key in ("RC_PROJECT_GROUPS", "RC_RESUME", "RC_SPAWN", "RC_NOTIFY_URL"):
            if key not in extra:
                env.pop(key, None)
        return subprocess.run(
            ["bash", str(REPO / script), *args],
            capture_output=True,
            text=True,
            env=env,
        )

    def _launcher_env(self) -> dict[str, str]:
        if DARWIN:
            with (self.home / LAUNCHER_PLIST).open("rb") as f:
                return plistlib.load(f)["EnvironmentVariables"]
        lines = (self.home / UNIT).read_text().splitlines()
        pairs = (ln.removeprefix("Environment=").partition("=") for ln in lines)
        return {k: v for k, _, v in pairs if k.startswith("RC_")}

    def test_project_groups_reach_the_service(self):
        # bash's own GROUPS array swallowed the assignment, so this came back as a gid
        done = self._run("install.sh", RC_PROJECT_GROUPS="work,hobby")
        self.assertEqual(done.returncode, 0, done.stderr)
        self.assertEqual(self._launcher_env()["RC_PROJECT_GROUPS"], "work,hobby")

    def test_a_rerun_keeps_what_the_last_install_set(self):
        self._run("install.sh", RC_RESUME="fork", RC_SPAWN="worktree")
        done = self._run("install.sh")
        self.assertEqual(done.returncode, 0, done.stderr)
        env = self._launcher_env()
        self.assertEqual((env["RC_RESUME"], env["RC_SPAWN"]), ("fork", "worktree"))
        self._run("install.sh", RC_RESUME="off")  # an explicit value still wins
        self.assertEqual(self._launcher_env()["RC_RESUME"], "off")

    def test_a_rerun_keeps_custom_binaries_and_an_empty_value_clears(self):
        custom = self.home / "mytools"
        custom.mkdir()
        claude = custom / "claude"
        shutil.copy(self.bin / "claude", claude)
        self._run("install.sh", RC_CLAUDE_BIN=str(claude), RC_SNAPSHOT="1")
        self.env.pop("RC_TMUX_BIN")
        self._run("install.sh")
        env = self._launcher_env()
        self.assertEqual((env["RC_CLAUDE_BIN"], env["RC_SNAPSHOT"]), (str(claude), "1"))
        self._run("install.sh", RC_SNAPSHOT="")
        self.assertEqual(self._launcher_env()["RC_SNAPSHOT"], "")

    def test_a_first_install_uses_the_defaults(self):
        self._run("install.sh")
        env = self._launcher_env()
        self.assertEqual(
            (env["RC_LAUNCHER_PORT"], env["RC_RESUME"]), ("8787", "continue")
        )

    def test_a_group_list_that_is_a_leftover_gid_is_dropped(self):
        self._run("install.sh", RC_PROJECT_GROUPS="20")  # what the old script wrote
        self._run("install.sh", RC_RESUME="continue")
        self.assertEqual(self._launcher_env()["RC_PROJECT_GROUPS"], "")

    @unittest.skipUnless(DARWIN, "launchd plists")
    def test_a_failed_lint_leaves_the_installed_plists_as_they_were(self):
        self._run("install.sh")
        before = (self.home / LAUNCHER_PLIST).read_bytes()
        self._stub("plutil", "exit 1\n")
        self._run("install.sh", RC_RESUME="off")
        self.assertEqual((self.home / LAUNCHER_PLIST).read_bytes(), before)
        self.assertEqual(list((self.home / "Library/LaunchAgents").glob("*.new")), [])

    @unittest.skipUnless(DARWIN, "launchd plists")
    def test_values_with_markup_make_a_valid_plist_and_logs_leave_tmp(self):
        done = self._run("install.sh", RC_NOTIFY_URL="https://x.test/t?a=1&b=<2>")
        self.assertEqual(done.returncode, 0, done.stderr)
        with (self.home / HEALTH_PLIST).open("rb") as f:
            health = plistlib.load(f)
        self.assertEqual(
            health["EnvironmentVariables"]["RC_NOTIFY_URL"],
            "https://x.test/t?a=1&b=<2>",
        )
        with (self.home / LAUNCHER_PLIST).open("rb") as f:
            out = plistlib.load(f)["StandardOutPath"]
        self.assertTrue(
            out.startswith(str(self.home / "Library/Logs/rc-launcher")), out
        )

    @unittest.skipUnless(DARWIN, "launchd plists")
    def test_a_bad_value_stops_before_the_running_service_is_touched(self):
        self._run("install.sh")
        self.calls.write_text("")
        self._stub("plutil", 'echo "plutil: broken" >&2; exit 1\n')
        done = self._run("install.sh")
        self.assertNotEqual(done.returncode, 0)
        self.assertNotIn("bootout", self.calls.read_text())

    def _launchctl(self) -> list[str]:
        """The launchctl verbs that were run, in order."""
        return [line.split()[1] for line in self.calls.read_text().splitlines()]

    def _https_ready(self) -> None:
        """An installed launcher, a certificate, and a `go` that writes what -o names."""
        self._run("install.sh", RC_RESUME="fork")
        tls = self.home / ".config/rc-launcher/tls"
        tls.mkdir()
        self.certificate = tls / "server.pem"
        subprocess.run(
            ["openssl", "req", "-x509", "-nodes", "-newkey", "rsa:2048", "-days", "2"]
            + ["-subj", "/CN=test", "-keyout", os.devnull, "-out", self.certificate],
            check=True,
            capture_output=True,
        )
        self._stub("go", 'while [ "$1" != -o ]; do shift; done; echo built > "$2"\n')
        self.calls.write_text("")

    @unittest.skipUnless(DARWIN, "launchd plists")
    def test_https_runs_beside_the_launcher_with_its_settings(self):
        self._https_ready()
        before = (self.home / LAUNCHER_PLIST).read_bytes()
        done = self._run("install.sh", "--https")
        self.assertEqual(done.returncode, 0, done.stderr)
        self.assertEqual((self.home / LAUNCHER_PLIST).read_bytes(), before)
        self.assertEqual(self._launchctl(), ["enable", "bootout", "bootstrap"])
        self.assertNotIn("rc-launcher", self.calls.read_text())
        service = plistlib.loads((self.home / HTTPS_PLIST).read_bytes())
        rcgo = self.home / ".local/bin/rcgo"
        self.assertEqual(rcgo.read_text(), "built\n")
        self.assertEqual(service["ProgramArguments"], [str(rcgo)])
        ports = {"RC_LAUNCHER_PORT": "8789", "RC_TLS_PORT": "8788"}
        self.assertEqual(service["EnvironmentVariables"], self._launcher_env() | ports)
        self.assertEqual(service["Label"], "com.matt.rc-https")
        logs = {Path(service[f"Standard{k}Path"]).name for k in ("Out", "Error")}
        self.assertEqual(logs, {"rc-https.log", "rc-https.err"})
        self.calls.write_text("")
        self._run("uninstall.sh")
        self.assertFalse((self.home / HTTPS_PLIST).exists())
        self.assertRegex(self.calls.read_text(), r"bootout gui/\d+/com.matt.rc-https")

    @unittest.skipUnless(DARWIN, "launchd plists")
    def test_https_tries_again_while_the_old_service_is_still_leaving(self):
        self._https_ready()
        self._stub(
            "launchctl",
            f'echo launchctl "$@" >> "{self.calls}"\n'
            f'[ "$1" != bootstrap ] || [ "$(grep -c bootstrap "{self.calls}")" = 2 ]\n',
        )
        done = self._run("install.sh", "--https")
        self.assertEqual(done.returncode, 0, done.stdout)
        self.assertEqual(self._launchctl()[-2:], ["bootstrap", "bootstrap"])

    @unittest.skipUnless(DARWIN, "launchd plists")
    def test_https_refuses_a_port_the_launcher_already_has(self):
        self._https_ready()
        self._run("install.sh", RC_LAUNCHER_PORT="8788")
        self.calls.write_text("")
        done = self._run("install.sh", "--https")
        self.assertEqual((done.returncode, self._launchctl()), (1, []))

    @unittest.skipUnless(DARWIN, "launchd plists")
    def test_https_without_a_certificate_or_a_build_loads_nothing(self):
        self._https_ready()
        self._stub("go", "exit 1\n")
        no_build = self._run("install.sh", "--https")
        self.assertIn("go build failed", no_build.stdout)
        self._stub("go", 'while [ "$1" != -o ]; do shift; done; echo built > "$2"\n')
        self.certificate.write_text("")
        empty = self._run("install.sh", "--https")
        self.certificate.unlink()
        missing = self._run("install.sh", "--https")
        self.assertIn("no valid certificate", empty.stdout)
        self.assertIn("no valid certificate", missing.stdout)
        codes = [r.returncode for r in (no_build, empty, missing)]
        self.assertEqual(codes, [1, 1, 1])
        self.assertFalse((self.home / HTTPS_PLIST).exists())
        self.assertEqual(self.calls.read_text(), "")

    def test_uninstall_removes_the_hook_even_with_no_session_left(self):
        self._stub("tmux", "exit 0\n")  # lists no sessions: grep finds nothing
        self._run("install.sh")
        settings = self.home / ".claude/settings.json"
        self.assertIn("rc_state_hook", settings.read_text())
        done = self._run("uninstall.sh")
        self.assertEqual(done.returncode, 0, done.stderr)
        self.assertNotIn("rc_state_hook", settings.read_text())

    @unittest.skipIf(DARWIN, "systemd unit")
    def test_a_restart_leaves_the_tmux_server_alone(self):
        self._run("install.sh")
        self.assertIn("KillMode=process", (self.home / UNIT).read_text())


class GuardShimTest(unittest.TestCase):
    def _shim(self, code: int) -> tuple[int, str]:
        script = (
            f'source "{REPO}/rc_guard.sh"; _RC_GUARD_DIR=$(mktemp -d); '
            f'printf "import sys; sys.exit({code})" > "$_RC_GUARD_DIR/rc_guard.py"; '
            '_rc_guard; echo "$?|$_RC_GUARD_ARGS"'
        )
        out = subprocess.run(["bash", "-c", script], capture_output=True, text=True)
        status, _, args = out.stdout.strip().partition("|")
        return int(status), args

    def test_only_the_fresh_code_means_fresh(self):
        self.assertEqual(self._shim(0), (0, ""))
        self.assertEqual(self._shim(1), (1, ""))
        # python itself exits 2 when it cannot open the script or hits a usage error
        self.assertEqual(self._shim(2), (1, ""))
        self.assertEqual(self._shim(10), (0, "--new"))
