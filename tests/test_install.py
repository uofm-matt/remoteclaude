"""install.sh and uninstall.sh run for real against a throwaway HOME, with launchctl,
systemctl, loginctl and tmux replaced by recorders on PATH. Nothing here touches the user's
LaunchAgents, services, tmux server or settings.json."""

import os
import json
import plistlib
import shlex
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
HEALTH_UNIT = ".config/systemd/user/rc-healthcheck.service"
HTTPS_UNIT = ".config/systemd/user/rc-https.service"
ODD = """a b's "c" \\d $HOME %h #1"""  # what a shell, sed, XML or systemd would take apart


@unittest.skipUnless(shutil.which("bash"), "bash not installed")
class InstallTest(unittest.TestCase):
    def setUp(self):
        self.home = Path(tempfile.mkdtemp(prefix="rci-", dir="/tmp"))
        self.addCleanup(shutil.rmtree, self.home, True)
        self.bin = self.home / "bin"
        self.bin.mkdir()
        self.calls = self.home / "calls.txt"
        for name in ("systemctl", "loginctl", "tmux", "claude"):
            self._stub(name, f'echo "{name} $*" >> "{self.calls}"\n')
        # print is how uninstall.sh asks whether an agent is still loaded
        self._stub(
            "launchctl", f'echo "launchctl $*" >> "{self.calls}"\n[ "$1" != print ]\n'
        )
        self._stub("sleep", "")
        self.linux = not DARWIN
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
        if not self.linux:
            with (self.home / LAUNCHER_PLIST).open("rb") as f:
                return plistlib.load(f)["EnvironmentVariables"]
        return self._unit_env(UNIT)

    def _unit_env(self, unit: str) -> dict[str, str]:
        """The unit's Environment= lines as systemd reads them: quotes and backslashes as in
        a shell, and %% for a percent sign."""
        lines = (self.home / unit).read_text().splitlines()
        values = [
            shlex.split(ln.removeprefix("Environment="))
            for ln in lines
            if ln.startswith("Environment=")
        ]
        self.assertEqual({len(v) for v in values}, {1}, values)
        return dict(self._percent(v).split("=", 1) for (v,) in values)

    def _percent(self, value: str) -> str:
        """A single % starts a specifier, which systemd expands or refuses."""
        self.assertNotIn("%", value.replace("%%", ""))
        return value.replace("%%", "%")

    def _as_linux(self) -> None:
        """What the scripts do on Linux, whatever this runs on."""
        self._stub("uname", "echo Linux\n")
        self.linux = True

    def test_project_groups_reach_the_service(self):
        # bash's own GROUPS array swallowed the assignment, so this came back as a gid
        done = self._run("install.sh", RC_PROJECT_GROUPS="work,hobby")
        self.assertEqual(done.returncode, 0, done.stderr)
        self.assertEqual(self._launcher_env()["RC_PROJECT_GROUPS"], "work,hobby")

    def test_a_rerun_keeps_what_the_last_install_set(self):
        given = {
            "RC_RESUME": "fork",
            "RC_SPAWN": "worktree",
            "RC_ROOT_PARENTS": "/a,/b",
        }
        self._run("install.sh", **given)
        done = self._run("install.sh")
        self.assertEqual(done.returncode, 0, done.stderr)
        self.assertLessEqual(given.items(), self._launcher_env().items())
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

    def test_the_page_is_on_the_network_only_when_asked_for(self):
        done = self._run("install.sh")
        self.assertEqual(self._launcher_env()["RC_LAUNCHER_BIND"], "127.0.0.1")
        self.assertIn("http://localhost:8787/?token=", done.stdout)
        self.assertNotRegex(done.stdout, r"http://(?!localhost)")
        for given in ({"RC_LAUNCHER_BIND": "0.0.0.0"}, {}):  # and a re-run keeps it
            done = self._run("install.sh", **given)
            self.assertEqual(self._launcher_env()["RC_LAUNCHER_BIND"], "0.0.0.0")
            self.assertNotIn("http://localhost", done.stdout)
        done = self._run("install.sh", RC_LAUNCHER_BIND="10.9.8.7")
        self.assertIn("http://10.9.8.7:8787/?token=", done.stdout)
        done = self._run("install.sh", RC_LAUNCHER_BIND="")
        self.assertIn("http://localhost:8787/?token=", done.stdout)

    def test_a_first_install_uses_the_defaults(self):
        self._run("install.sh")
        env = self._launcher_env()
        self.assertEqual(
            (env["RC_LAUNCHER_PORT"], env["RC_RESUME"]), ("8787", "continue")
        )

    def test_a_group_list_that_is_a_leftover_gid_is_dropped(self):
        # what the old script wrote
        self._run("install.sh", RC_PROJECT_GROUPS=str(os.getgid()))
        self._run("install.sh", RC_RESUME="continue")
        self.assertEqual(self._launcher_env()["RC_PROJECT_GROUPS"], "")

    def test_a_group_folder_named_by_digits_stays(self):
        self._run("install.sh", RC_PROJECT_GROUPS="2026")
        self._run("install.sh")
        self.assertEqual(self._launcher_env()["RC_PROJECT_GROUPS"], "2026")

    def test_an_old_python_is_refused_before_anything_is_installed(self):
        self._stub(
            "python3", 'case "$1" in -V) echo Python 3.9.6 ;; *) exit 1 ;; esac\n'
        )
        done = self._run("install.sh")
        self.assertEqual(done.returncode, 1)
        self.assertRegex(done.stdout, r"needs Python 3\.12 .*Python 3\.9\.6")
        self.assertFalse(self.calls.exists())
        self.assertFalse((self.home / ".config").exists())
        for minor, code in ((11, 1), (12, 0)):
            self._stub(
                "python3",
                f"""case "$1 $2" in
  "-c import sys;"*) exec "{sys.executable}" -c "import sys; sys.version_info = (3, {minor}); $2" ;;
esac
exec "{sys.executable}" "$@"
""",
            )
            self.assertEqual(self._run("install.sh").returncode, code, minor)

    def test_a_port_that_cannot_work_is_refused(self):
        for port in ("878o", "0", "00", "65536", ""):
            done = self._run("install.sh", RC_LAUNCHER_PORT=port)
            self.assertEqual(done.returncode, 1, port)
            self.assertIn("RC_LAUNCHER_PORT", done.stdout)
        self.assertFalse(self.calls.exists())

    def test_an_ipv6_address_is_refused(self):
        for bind in ("::", "::1", "fd00::1"):
            done = self._run("install.sh", RC_LAUNCHER_BIND=bind)
            self.assertEqual(done.returncode, 1, bind)
            self.assertIn("RC_LAUNCHER_BIND", done.stdout + done.stderr)
            self.assertFalse((self.home / ".config/rc-launcher/token").exists())

    @unittest.skipUnless(DARWIN, "launchd plists")
    def test_a_port_of_the_https_service_is_refused(self):
        self._https_ready()
        self._run("install.sh", "--https")
        self.calls.write_text("")
        for port in ("8789", "08789"):
            done = self._run("install.sh", RC_LAUNCHER_PORT=port)
            self.assertEqual((done.returncode, self.calls.read_text()), (1, ""), port)

    def test_a_port_is_written_as_the_number_it_is(self):
        self._run("install.sh", RC_LAUNCHER_PORT="09001")
        self.assertEqual(self._launcher_env()["RC_LAUNCHER_PORT"], "9001")

    def test_a_value_of_two_lines_is_refused(self):
        # the second would be a line of the unit file
        self._as_linux()
        for name in ("RC_PROJECT_GROUPS", "RC_NOTIFY_URL", "RC_MODEL"):
            value = "https://a\nExecStartPre=/bin/false"
            done = self._run("install.sh", **{name: value})
            self.assertEqual(done.returncode, 1, name)
            self.assertIn("one line", done.stdout)
        self.assertFalse((self.home / UNIT).exists())

    def test_the_share_of_the_session_it_runs_in_is_not_a_choice(self):
        kept = str(self.home / "kept")
        self._run("install.sh", RC_SHARE_DIR=kept)
        done = self._run(
            "install.sh", RC_REMOTE="rc-a", RC_SHARE_DIR=str(self.home / "older")
        )
        self.assertEqual(self._launcher_env()["RC_SHARE_DIR"], kept)
        self.assertIn("RC_SHARE_DIR", done.stdout)

    def test_it_runs_from_a_folder_that_cdpath_also_has(self):
        other = self.home / "else"
        (other / REPO.name).mkdir(parents=True)
        done = subprocess.run(
            ["bash", f"{REPO.name}/install.sh", "--help"],
            cwd=REPO.parent,
            env=self.env | {"CDPATH": str(other)},
            capture_output=True,
            text=True,
        )
        self.assertEqual(done.returncode, 0, done.stderr)

    def test_an_argument_it_does_not_know_installs_nothing(self):
        got = {
            arg: self._run("install.sh", *arg.split()).returncode
            for arg in ("--relaod", "--reload --htps", "-h")
        }
        self.assertEqual(got, {"--relaod": 2, "--reload --htps": 2, "-h": 0})
        self.assertFalse(self.calls.exists())

    def test_the_model_pin_reaches_the_service_and_stays(self):
        self._run("install.sh")
        self.assertNotIn("RC_MODEL", self._launcher_env())  # the launcher's own pin
        self._run("install.sh", RC_MODEL="claude-opus-5-6")
        self._run("install.sh")
        self.assertEqual(self._launcher_env()["RC_MODEL"], "claude-opus-5-6")
        self._run("install.sh", RC_MODEL="")  # a pin of nothing: no --model at all
        self._run("install.sh")
        self.assertEqual(self._launcher_env()["RC_MODEL"], "")

    def test_a_token_written_by_hand_is_closed_to_others(self):
        token = self.home / ".config/rc-launcher/token"
        token.parent.mkdir(parents=True)
        token.write_text("by-hand\n")
        token.chmod(0o644)
        self._run("install.sh")
        self.assertEqual(token.read_text(), "by-hand\n")
        self.assertEqual(stat.S_IMODE(token.stat().st_mode), 0o600)

    def test_a_tmux_that_moved_is_looked_for_again(self):
        old = self.home / "old-tmux"
        shutil.copy(self.bin / "tmux", old)
        self._run("install.sh", RC_TMUX_BIN=str(old))
        old.unlink()
        self.env.pop("RC_TMUX_BIN")
        done = self._run("install.sh")
        self.assertEqual(done.returncode, 0, done.stderr)
        self.assertEqual(self._launcher_env()["RC_TMUX_BIN"], str(self.bin / "tmux"))

    def test_an_address_the_watchdog_cannot_use_is_refused(self):
        done = self._run("install.sh", RC_NOTIFY_URL="ntfy.sh/topic")
        self.assertEqual(done.returncode, 1)
        self.assertIn("RC_NOTIFY_URL", done.stdout)
        self.assertFalse(self.calls.exists())

    def test_systemd_gets_every_value_as_it_was_given(self):
        self._as_linux()
        given = {"RC_PROJECTS_PARENT": ODD, "RC_PROJECT_GROUPS": "work, hobby"}
        url = "https://ntfy.test/t?title=RC%20down"
        for extra in (given | {"RC_NOTIFY_URL": url}, {}):  # and a re-run keeps them
            if not extra:
                self.env.pop("RC_PROJECTS_PARENT")
            done = self._run("install.sh", **extra)
            self.assertEqual(done.returncode, 0, done.stderr)
            env = self._launcher_env()
            self.assertEqual({k: env[k] for k in given}, given)
            self.assertEqual(self._unit_env(HEALTH_UNIT)["RC_NOTIFY_URL"], url)

    def test_systemd_starts_a_repo_in_a_folder_with_an_odd_name(self):
        self._as_linux()
        repo = self.home / ODD.replace("/", "")
        repo.mkdir()
        for name in ("install.sh", "rc_service.sh", "rc_state_hook.py", "rc_state.py"):
            shutil.copy(REPO / name, repo)
        done = self._run(str(repo / "install.sh"))
        self.assertEqual(done.returncode, 0, done.stderr)
        unit = dict(
            line.split("=", 1)
            for line in (self.home / UNIT).read_text().splitlines()
            if "=" in line
        )
        script = shlex.split(unit["ExecStart"])[1]
        self.assertNotIn("$", script.replace("$$", ""))  # one $ names a variable there
        script = self._percent(script.replace("$$", "$"))
        self.assertEqual(script, str(repo / "rc_launcher.py"))
        self.assertEqual(self._percent(unit["WorkingDirectory"]), str(repo))

    def test_a_rerun_reads_a_unit_from_before_values_were_quoted(self):
        self._as_linux()
        unit = self.home / UNIT
        unit.parent.mkdir(parents=True)
        unit.write_text("[Service]\nEnvironment=RC_RESUME=fork\n")
        self._run("install.sh")
        self.assertEqual(self._launcher_env()["RC_RESUME"], "fork")

    def test_a_bind_address_of_two_lines_is_refused_for_https(self):
        self._as_linux()
        self._https_ready()
        value = "10.0.0.5\nExecStartPre=/bin/false"
        done = self._run("install.sh", "--https", RC_TLS_BIND=value)
        self.assertEqual(done.returncode, 1, done.stdout + done.stderr)
        self.assertIn("one line", done.stdout)
        self.assertFalse((self.home / ".config/systemd/user/rc-https.service").exists())

    def test_linux_refuses_a_port_of_the_https_service(self):
        self._as_linux()
        self._https_ready()
        self._run("install.sh", "--https")
        done = self._run("install.sh", RC_LAUNCHER_PORT="8788")
        self.assertEqual(done.returncode, 1)
        self.assertIn("HTTPS service", done.stdout)

    def test_a_rerun_on_linux_restarts_the_launcher(self):
        self._as_linux()
        self._run("install.sh")
        self.calls.write_text("")
        self._run("install.sh", RC_RESUME="fork")
        self.assertIn(
            "systemctl --user restart rc-launcher.service", self.calls.read_text()
        )

    def test_linux_says_when_the_launcher_will_not_outlive_the_login(self):
        self._as_linux()
        self.assertNotIn("enable-linger", self._run("install.sh").stdout)
        self._stub("loginctl", "exit 1\n")
        self._stub("hostname", "exit 1\n")  # as on a host whose hostname has no -I
        done = self._run("install.sh", RC_LAUNCHER_BIND="0.0.0.0")
        self.assertEqual(done.returncode, 0, done.stderr)
        self.assertIn("sudo loginctl enable-linger", done.stdout)
        self.assertIn("http://<host-ip>:8787", done.stdout)

    @unittest.skipUnless(DARWIN, "launchd plists")
    def test_a_rerun_tries_again_while_the_old_launcher_is_still_leaving(self):
        self._stub(
            "launchctl",
            f'echo launchctl "$@" >> "{self.calls}"\n'
            f'[ "$1" != bootstrap ] || [ "$(grep -c bootstrap "{self.calls}")" != 1 ]\n',
        )
        done = self._run("install.sh")
        self.assertEqual(done.returncode, 0, done.stdout)
        loads = [c for c in self.calls.read_text().splitlines() if "bootstrap" in c]
        self.assertEqual(
            [Path(c).stem for c in loads],
            ["com.matt.rc-launcher"] * 2 + ["com.matt.rc-healthcheck"],
        )
        self._stub("launchctl", '[ "$1" != bootstrap ]\n')
        never = self._run("install.sh")
        self.assertEqual(never.returncode, 1)
        self.assertIn("did not load com.matt.rc-launcher", never.stdout)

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
        self.assertIn(
            str(Path(shutil.which("python3")).parent),  # claude may be a script too
            health["EnvironmentVariables"]["PATH"].split(":"),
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
    def test_https_keeps_the_address_it_was_given(self):
        self._https_ready()
        for given in ({"RC_TLS_BIND": "127.0.0.1"}, {}):
            done = self._run("install.sh", "--https", **given)
            self.assertEqual(done.returncode, 0, done.stderr)
            service = plistlib.loads((self.home / HTTPS_PLIST).read_bytes())
            self.assertEqual(
                service["EnvironmentVariables"]["RC_TLS_BIND"], "127.0.0.1"
            )
        self._run("install.sh", "--https", RC_TLS_BIND="")
        service = plistlib.loads((self.home / HTTPS_PLIST).read_bytes())
        self.assertNotIn("RC_TLS_BIND", service["EnvironmentVariables"])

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

    def test_https_on_linux_is_a_unit_beside_the_launcher(self):
        self._as_linux()
        self._https_ready()
        before = (self.home / UNIT).read_bytes()
        done = self._run("install.sh", "--https", RC_TLS_BIND="127.0.0.1")
        self.assertEqual(done.returncode, 0, done.stdout + done.stderr)
        self.assertEqual((self.home / UNIT).read_bytes(), before)
        rcgo = self.home / ".local/bin/rcgo"
        self.assertEqual(rcgo.read_text(), "built\n")
        unit = (self.home / HTTPS_UNIT).read_text()
        self.assertIn(f'ExecStart="{rcgo}"', unit)
        self.assertIn("KillMode=process", unit)  # a restart must leave tmux alone
        own = {
            "RC_LAUNCHER_PORT": "8789",
            "RC_TLS_PORT": "8788",
            "RC_TLS_BIND": "127.0.0.1",
        }
        self.assertEqual(self._unit_env(HTTPS_UNIT), self._launcher_env() | own)
        calls = self.calls.read_text()
        self.assertIn("systemctl --user restart rc-https.service", calls)
        self.assertNotIn("rc-launcher", calls)
        self._run("install.sh", "--https")  # a re-run keeps the address
        self.assertEqual(self._unit_env(HTTPS_UNIT)["RC_TLS_BIND"], "127.0.0.1")
        self.calls.write_text("")
        self.assertEqual(self._run("uninstall.sh").returncode, 0)
        self.assertFalse((self.home / HTTPS_UNIT).exists())
        self.assertIn("disable --now rc-https.service", self.calls.read_text())

    def test_https_on_linux_keeps_a_value_as_it_was_given(self):
        self._as_linux()
        self._https_ready()
        self._run("install.sh", RC_PROJECTS_PARENT=ODD)
        done = self._run("install.sh", "--https")
        self.assertEqual(done.returncode, 0, done.stdout)
        self.assertEqual(self._unit_env(HTTPS_UNIT)["RC_PROJECTS_PARENT"], ODD)

    def test_https_on_linux_that_systemd_refuses_says_so(self):
        self._as_linux()
        self._https_ready()
        self._stub("systemctl", '[ "$2" != restart ]\n')
        done = self._run("install.sh", "--https")
        self.assertEqual(done.returncode, 1)
        self.assertIn("did not start", done.stdout)

    def test_uninstall_removes_the_hook_even_with_no_session_left(self):
        self._stub("tmux", "exit 0\n")  # lists no sessions: grep finds nothing
        self._run("install.sh")
        settings = self.home / ".claude/settings.json"
        self.assertIn("rc_state_hook", settings.read_text())
        done = self._run("uninstall.sh")
        self.assertEqual(done.returncode, 0, done.stderr)
        self.assertNotIn("rc_state_hook", settings.read_text())

    def test_uninstall_closes_the_launchers_sessions_and_its_own_last(self):
        # last, because ending the session this runs in ends the script. rc-gone ended
        # after it was listed, and "rc-b c" is no name the launcher gives
        self._stub(
            "tmux",
            f"""echo "tmux $*" >> "{self.calls}"
case "$1 $*" in
  list-sessions*) printf "rc-a\\nrc-gone\\nmine\\nrc-b c\\nrc-grp+d\\n" ;;
  display-message*) echo rc-a ;;
  *=rc-gone) exit 1 ;;
esac
""",
        )
        self._run("install.sh")
        self.env.pop("RC_TMUX_BIN")  # found in the service, not on PATH
        (self.bin / "tmux").rename(self.home / "tmux-elsewhere")
        self._run("install.sh", RC_TMUX_BIN=str(self.home / "tmux-elsewhere"))
        self.calls.write_text("")
        done = self._run("uninstall.sh", TMUX="/x,1,0")
        self.assertEqual(done.returncode, 0, done.stdout + done.stderr)
        calls = self.calls.read_text().splitlines()
        self.assertEqual(
            [c for c in calls if "kill" in c],
            [f"tmux kill-session -t =rc-{name}" for name in ("gone", "grp+d", "a")],
        )

    def test_uninstall_asks_the_tmux_server_the_launcher_uses(self):
        # TMUX names the server of the session this runs in, which can be another one, and
        # TMUX_TMPDIR the folder of the servers a shell starts
        self._stub(
            "tmux",
            f"""[ "$1" = display-message ] || echo "$1 [$TMUX$TMUX_TMPDIR]" >> "{self.calls}"
[ "$1" != list-sessions ] || echo rc-a
""",
        )
        self._run("install.sh")
        self.calls.write_text("")
        self._run("uninstall.sh", TMUX="/tmp/other,1,0", TMUX_TMPDIR="/tmp/other")
        calls = self.calls.read_text().splitlines()
        self.assertIn("kill-session []", calls)
        self.assertEqual([c for c in calls if "other" in c], [])

    def test_uninstall_says_when_there_is_no_tmux_to_ask(self):
        self._run("install.sh")
        (self.bin / "tmux").unlink()
        tools = self.home / "tools"  # a PATH without the tmux of this computer
        tools.mkdir()
        for name in ("bash", "python3", "dirname", "id", "rm", "uname", "grep", "sed"):
            (tools / name).symlink_to(shutil.which(name))
        self.env.pop("RC_TMUX_BIN")
        done = self._run("uninstall.sh", PATH=f"{self.bin}:{tools}")
        self.assertEqual(done.returncode, 1)
        self.assertIn("no tmux", done.stdout)

    def test_uninstall_says_when_it_could_not_look_or_delete(self):
        self._stub("tmux", "echo protocol version mismatch >&2; exit 1\n")
        self._run("install.sh")
        self._stub("rm", "exit 1\n")
        done = self._run("uninstall.sh")
        self.assertEqual(done.returncode, 1)
        self.assertIn("protocol version mismatch", done.stdout)
        self.assertIn("could not delete", done.stdout)

    def test_uninstall_is_done_when_no_tmux_runs(self):
        for said in (
            "no server running on /tmp/tmux-501/default",
            "error connecting to /tmp/tmux-501/default (No such file or directory)",
        ):
            self._stub("tmux", f"echo '{said}' >&2; exit 1\n")
            self._run("install.sh")
            done = self._run("uninstall.sh")
            self.assertEqual(done.returncode, 0, done.stdout)

    def test_uninstall_says_when_a_session_stays(self):
        self._stub(
            "tmux", '[ "$1" != list-sessions ] || echo rc-a; [ "$1" != kill-session ]\n'
        )
        self._run("install.sh")
        done = self._run("uninstall.sh")
        self.assertEqual(done.returncode, 1)
        self.assertIn("tmux did not close rc-a", done.stdout)

    def test_uninstall_goes_on_after_a_failure_and_says_what_is_left(self):
        self._run("install.sh")
        settings = self.home / ".claude/settings.json"
        settings.write_text("{broken")
        done = self._run("uninstall.sh")
        self.assertEqual(done.returncode, 1)
        self.assertIn("the state hook is still in", done.stdout)
        self.assertNotIn("unloaded", done.stdout)
        self.assertEqual(settings.read_text(), "{broken")
        self.assertFalse((self.home / (LAUNCHER_PLIST if DARWIN else UNIT)).exists())

    def test_uninstall_says_when_a_service_stays(self):
        self._run("install.sh")
        self._stub("launchctl", "exit 0\n")  # print finds it every time
        self._stub("systemctl", "exit 1\n")
        done = self._run("uninstall.sh")
        self.assertEqual(done.returncode, 1)
        self.assertRegex(done.stdout, r"!! (launchd still has|systemd did not stop)")

    @unittest.skipUnless(DARWIN, "launchd plists")
    def test_uninstall_waits_for_launchd_to_let_go(self):
        self._run("install.sh")
        self._stub(
            "launchctl",
            f'echo "$1" >> "{self.calls}"\n[ "$1" = print ] && [ "$(grep -c print "{self.calls}")" -lt 3 ]\n',
        )
        done = self._run("uninstall.sh")
        self.assertEqual(done.returncode, 0, done.stdout)

    def test_uninstall_says_when_systemd_does_not_reload(self):
        self._as_linux()
        self._run("install.sh")
        self._stub("systemctl", '[ "$2" != daemon-reload ]\n')
        done = self._run("uninstall.sh")
        self.assertEqual(done.returncode, 1)
        self.assertIn("did not reload", done.stdout)

    def test_uninstall_looks_for_a_tmux_that_moved(self):
        self._stub(
            "tmux",
            f'echo "tmux $*" >> "{self.calls}"; [ "$1" != list-sessions ] || echo rc-a\n',
        )
        self._run("install.sh")
        self._run("uninstall.sh", RC_TMUX_BIN=str(self.home / "gone"))
        self.assertIn("tmux kill-session -t =rc-a", self.calls.read_text())

    def test_a_second_uninstall_stops_what_the_first_could_not(self):
        self._as_linux()
        self._run("install.sh")
        self._stub("systemctl", "exit 1\n")
        self.assertEqual(self._run("uninstall.sh").returncode, 1)
        self._stub("systemctl", f'echo "systemctl $*" >> "{self.calls}"\n')
        self.calls.write_text("")
        self.assertEqual(self._run("uninstall.sh").returncode, 0)
        calls = self.calls.read_text()
        self.assertIn("disable --now rc-launcher.service", calls)
        self.assertIn("disable --now rc-healthcheck.timer", calls)
        self.assertEqual(list((self.home / UNIT).parent.glob("rc-*")), [])

    def test_the_hook_goes_after_the_repo_has_moved(self):
        self._run("install.sh")
        settings = self.home / ".claude/settings.json"
        settings.write_text(settings.read_text().replace(str(REPO), "/else where"))
        quoted = "python3 '/else where/rc_state_hook.py'"
        settings.write_text(
            settings.read_text().replace("python3 /else where/rc_state_hook.py", quoted)
        )
        self._run("install.sh")
        self.assertNotIn("/else where", settings.read_text())
        settings.write_text(settings.read_text().replace(str(REPO), "/elsewhere"))
        self._run("uninstall.sh")
        self.assertEqual(json.loads(settings.read_text()), {"hooks": {}})

    def test_a_restart_leaves_the_tmux_server_alone(self):
        self._as_linux()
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

    def test_a_cd_that_prints_does_not_hide_the_script(self):
        # as with CDPATH, or a chpwd hook that lists the folder
        noisy = 'cd() { builtin cd "$@" && echo a listing; }'
        script = f'{noisy}; source "{REPO}/rc_guard.sh"; echo "$_RC_GUARD_DIR"'
        out = subprocess.run(["bash", "-c", script], capture_output=True, text=True)
        self.assertEqual(out.stdout.strip(), str(REPO))

    def test_only_the_fresh_code_means_fresh(self):
        self.assertEqual(self._shim(0), (0, ""))
        self.assertEqual(self._shim(1), (1, ""))
        # python itself exits 2 when it cannot open the script or hits a usage error
        self.assertEqual(self._shim(2), (1, ""))
        self.assertEqual(self._shim(10), (0, "--new"))
