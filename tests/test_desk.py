"""Desk (non-remote) claude sessions: the ps/lsof scan that finds them, the cwd
boundary that scopes them to one project, the SIGTERM -> wait -> SIGKILL takeover, and the
TTL cache the 5s status poll leans on. All on canned probe output — no real process is
ever scanned or signalled."""

import contextlib
import json
import os
import shutil
import signal
import subprocess
import tempfile
import threading
import time
import unittest
from pathlib import Path
from unittest import mock

import rc_config
import rc_desk
import rc_sessions
import rc_tmux

from tests._harness import MockedToolsCase, desk, proc


class DeskTest(MockedToolsCase):
    def test_run_tolerates_missing_binary(self):
        def boom(cmd, **kw):
            raise OSError("no such tool")

        subprocess.run = boom
        self.assertEqual(rc_desk._run(["nope"]), "")

    def test_alive_reflects_os_kill(self):
        self.alive = {42}
        self.assertTrue(rc_desk._alive(42))
        self.assertFalse(rc_desk._alive(99))

    def test_cwds_via_proc_symlink(self):
        # both singletons are restored by the harness's restore_globals()
        os.path.islink = lambda p: p == "/proc/777/cwd"
        os.readlink = lambda p: "/the/cwd"
        self.assertEqual(rc_desk._cwds(["777"]), {"777": "/the/cwd"})
        self.assertEqual(self.calls, [])  # Linux never needs lsof

    def test_desktop_sessions_scopes_by_cwd(self):
        root = os.path.join(rc_config.PARENT, "proj")
        self.desk = {
            "111": desk(f"{root}/sub"),
            # 222 is an RC server, not a desktop client
            "222": desk(f"{root}/sub", command="claude remote-control"),
            # 333 isn't a claude process; 555 is a lookalike binary — loosening the
            # equality check to a substring match would include it
            "333": desk(f"{root}/sub", comm="grep"),
            # 444 lives in the SIBLING-PREFIX dir projx: real ~/projects has such pairs
            # (alpha/alpha-sub), and a bare startswith(root) mutant would cross-kill
            # it — the == root / root+os.sep boundary is load-bearing
            "444": desk(f"{root}x"),
            "555": desk(f"{root}/sub", comm="claude-helper"),
        }
        self.assertEqual(rc_desk.desktop_sessions("proj"), [111])

    def test_one_scan_feeds_both_badges_whatever_the_number_of_sessions(self):
        root = os.path.join(rc_config.PARENT, "proj")
        self.desk = {str(pid): desk(root) for pid in range(100, 120)}
        self.desk["200"] = desk(root, command="claude --remote-control proj")
        self.assertEqual(rc_desk.desk_projects(), ["proj"])
        self.assertEqual(rc_desk.rc_projects(), ["proj"])
        self.assertEqual(len(self.calls), 3)  # two ps and one lsof, not three per pid

    def test_a_session_that_exits_mid_scan_does_not_shift_the_others(self):
        # these pids are what the ✕ kills: each cwd must stay with its own pid when one in
        # the middle vanishes between the process list and the lookups
        root, run = rc_config.PARENT, subprocess.run
        left = [(1, f"{root}/p1", False), (3, f"{root}/p3", False)]
        for gone_after in ("comm=", "command="):

            def exits(cmd, **kw):
                answer = run(cmd, **kw)
                if gone_after in cmd:
                    self.desk.pop("2")
                return answer

            with self.subTest(gone_after=gone_after):
                self.desk = {p: desk(f"{root}/p{p}") for p in ("1", "2", "3")}
                subprocess.run = exits
                self.assertEqual(rc_desk._claude_pids(), left)

    def test_a_line_separator_in_one_sessions_arguments_stays_in_its_row(self):
        # ps escapes a newline but prints U+2028 as it is. Splitting there lost the
        # remote-control flag and let one session's text rewrite another's row, so a plain
        # stop would have signalled a desk session
        root = os.path.join(rc_config.PARENT, "proj")
        self.desk = {
            "111": desk(root),
            "222": desk(root, command="claude --model \u2028111 --remote-control p"),
        }
        self.assertEqual(rc_desk.desktop_sessions("proj"), [111])
        self.assertEqual(rc_desk.remote_sessions("proj"), [222])

    def test_a_session_whose_kind_is_unknown_is_shown_but_never_signalled(self):
        # the ps that tells a remote session from a desk one failed: guessing "desk" would
        # let the desk ✕ kill a remote session
        root = os.path.join(rc_config.PARENT, "proj")
        self.desk = {"222": desk(root, command="claude --remote-control proj")}
        self.responses = {"has-session": proc(returncode=1)}
        run = subprocess.run
        subprocess.run = lambda cmd, **kw: proc() if "command=" in cmd else run(cmd)
        self.assertEqual(rc_desk.desk_projects(), ["proj"])
        self.assertEqual(rc_sessions.desk_stop("proj"), ("idle", None))
        self.assertEqual(rc_sessions.stop("proj"), ("idle", None))
        self.assertEqual(self.killed, [])

    def test_the_launchers_own_login_probe_is_not_a_session(self):
        # `claude auth status` runs from the launcher's own directory while a scan may be
        # under way; it badged that project, and a desk ✕ there would have signalled it
        root = os.path.join(rc_config.PARENT, "proj")
        self.desk = {"111": desk(root, command="claude auth status", ppid=os.getpid())}
        self.assertEqual(rc_desk.desk_projects(), [])
        self.assertEqual(rc_desk.desktop_sessions("proj"), [])

    def test_a_root_added_later_badges_without_a_rescan(self):
        media = os.path.realpath(os.path.join(os.path.dirname(rc_config.PARENT), "m"))
        os.makedirs(os.path.join(media, "movie"))
        self.desk = {"111": desk(os.path.join(media, "movie"))}
        self.assertEqual(rc_desk.desk_projects(), [])
        Path(rc_config.ROOTS_FILE).write_text(json.dumps([media]))
        self.assertEqual(rc_desk.desk_projects(), ["m/movie"])
        self.assertEqual(self._scans(), 1)

    def test_takeover_sigterms_and_returns_pids(self):
        self.desk = {"111": desk(os.path.join(rc_config.PARENT, "proj"))}
        # after SIGTERM the process is gone -> _alive False, no SIGKILL
        self.alive = set()
        self.assertEqual(rc_desk.takeover("proj"), [111])
        self.assertIn((111, signal.SIGTERM), self.killed)

    def test_takeover_sigkills_straggler(self):
        self.desk = {"111": desk(os.path.join(rc_config.PARENT, "proj"))}
        self.alive = {111}  # survives SIGTERM -> forces the SIGKILL path
        # advance time past the 5s wait without real sleeping
        ticks = iter([0.0, 1.0, 10.0])
        time.monotonic = lambda: next(ticks, 100.0)  # restore_globals() puts it back
        sleeps = []
        time.sleep = lambda s: sleeps.append(s)
        rc_desk.takeover("proj")
        self.assertIn((111, signal.SIGKILL), self.killed)
        # the grace period must actually elapse first: deleting the wait loop kept
        # every test green while SIGKILL landed instantly
        self.assertTrue(sleeps, "SIGKILL fired without waiting out the SIGTERM grace")
        self.assertLess(
            self.killed.index((111, signal.SIGTERM)),
            self.killed.index((111, signal.SIGKILL)),
        )

    def test_desk_projects_finds_plain_claude_by_cwd(self):
        root = os.path.join(rc_config.PARENT, "proj")
        self.desk = {
            "111": desk(root),  # a desk session inside proj
            "222": desk(root, command="claude --remote-control proj"),  # RC server: out
            "333": desk("/somewhere/else"),  # outside PARENT: out
        }
        self.assertEqual(rc_desk.desk_projects(), ["proj"])

    def test_rc_projects_finds_external_remote_control_and_splits_from_desk(self):
        root = os.path.join(rc_config.PARENT, "proj")
        self.desk = {
            "111": desk(root),  # plain desk claude -> desk, not rc
            "222": desk(
                root, command="claude --remote-control proj"
            ),  # external RC -> rc
        }
        # the scan's processes split by kind, no overlap
        self.assertEqual(rc_desk.rc_projects(), ["proj"])
        self.assertEqual(rc_desk.desk_projects(), ["proj"])
        self.assertEqual(rc_desk.remote_sessions("proj"), [222])
        self.assertEqual(rc_desk.desktop_sessions("proj"), [111])

    def test_status_payload_runs_its_three_slow_probes_together(self):
        # one after another they made a cold page load wait for the sum of all three
        together = threading.Barrier(3, timeout=3)

        def probe(answer):
            def run(*_):
                together.wait()  # raises unless all three are in flight at once
                return answer

            return run

        with (
            mock.patch.object(rc_sessions, "login_status", probe("ok")),
            # extrc reads the scan again, which the cache answers in real use
            mock.patch.object(rc_desk, "desk_projects", probe(["proj"])),
            mock.patch.object(rc_desk, "rc_projects", list),
            mock.patch.object(rc_sessions.rc_git, "git_states", probe({"proj": {}})),
        ):
            p = rc_sessions.status_payload()
        self.assertEqual((p["login"], p["git"]), ("ok", {"proj": {}}))
        self.assertEqual(p["desk"], ["proj"])

    def test_status_payload_extrc_excludes_launcher_tmux_projects(self):
        # a project that has a launcher tmux rc- session shows as running, not external, even
        # though its claude is also --remote-control; only sessions started OUTSIDE go to extrc
        os.makedirs(os.path.join(rc_config.PARENT, "solo"))
        self.desk = {
            "222": desk(
                os.path.join(rc_config.PARENT, "proj"),
                command="claude --remote-control p",
            ),
            "333": desk(
                os.path.join(rc_config.PARENT, "solo"),
                command="claude --remote-control s",
            ),
        }
        self.responses = {
            "list-sessions": proc(stdout="rc-proj\n")
        }  # proj is a tmux rc- session
        p = rc_sessions.status_payload()
        self.assertEqual(p["running"], ["proj"])
        self.assertEqual(
            p["extrc"], ["solo"]
        )  # proj dropped (already running); solo kept

    def test_stop_invalidates_extrc_so_closed_session_does_not_reappear(self):
        # a same-dir tmux RC session is in rc_projects AND running while alive. After the
        # normal ✕ (stop), running drops it — stop() must also drop the rc_projects cache,
        # or extrc = rc_projects - running re-lists it with a spurious 📡 badge until the TTL.
        self.desk = {
            "222": desk(
                os.path.join(rc_config.PARENT, "proj"),
                command="claude --remote-control proj",
            )
        }
        self.responses = {
            "list-sessions": proc(stdout="rc-proj\n")
        }  # alive as a tmux rc-
        rc_desk.rc_projects()  # warm the cache with proj present
        # now it is stopped: has-session gone, graceful_stop confirms, the RC pid is dead
        seq = iter([True, False, False, False])
        self.addCleanup(setattr, rc_tmux, "has_session", rc_tmux.has_session)
        rc_tmux.has_session = lambda s: next(seq, False)
        rc_config.STOP_WAIT = 0
        self.desk = {}  # the RC pid is gone after the kill
        self.assertEqual(rc_sessions.stop("proj"), ("stopped", None))
        self.responses = {"list-sessions": proc(stdout="")}  # running() now empty
        self.assertEqual(rc_sessions.status_payload()["extrc"], [])  # not re-listed

    def test_stop_on_a_tmux_project_uses_tmux_not_a_pid_kill(self):
        # stop() checks tmux FIRST, so a project with a launcher tmux session takes the
        # graceful C-c path and its claude is never pid-killed — even though the same project
        # also has a --remote-control process (the external fallback must not fire here)
        self.desk = {
            "222": desk(
                os.path.join(rc_config.PARENT, "proj"),
                command="claude --remote-control proj",
            )
        }
        seq = iter([True, False, False, False])  # alive at entry, gone by graceful_stop
        self.addCleanup(setattr, rc_tmux, "has_session", rc_tmux.has_session)
        rc_tmux.has_session = lambda s: next(seq, False)
        rc_config.STOP_WAIT = 0
        self.assertEqual(rc_sessions.stop("proj"), ("stopped", None))
        self.assertEqual(self.killed, [])  # no pid SIGTERM/SIGKILL — took the tmux path
        self.assertTrue(any("send-keys" in c and "C-c" in c for c in self._cmds()))

    def test_close_remote_kills_only_the_rc_session(self):
        self.desk = {
            "111": desk(
                os.path.join(rc_config.PARENT, "proj")
            ),  # desk: must be left alone
            "222": desk(
                os.path.join(rc_config.PARENT, "proj"),
                command="claude --remote-control proj",
            ),
        }
        self.alive = set()  # dies on SIGTERM
        self.assertEqual(rc_desk.close_remote("proj"), [222])
        self.assertIn((222, signal.SIGTERM), self.killed)
        self.assertNotIn(
            (111, signal.SIGTERM), self.killed
        )  # the desk session survives

    def test_stop_falls_through_to_external_rc_when_no_tmux(self):
        # no tmux session -> plain stop() falls through and kills the external RC process,
        # so a caller need not know the launch method (ext=1 is redundant now); "idle" when
        # neither a tmux session nor an external RC process exists
        self.desk = {
            "222": desk(
                os.path.join(rc_config.PARENT, "proj"),
                command="claude --remote-control proj",
            )
        }
        self.responses = {"has-session": proc(returncode=1)}  # no tmux -> the fallback
        rc_desk.rc_projects()  # a warm cache the stop must invalidate
        self.alive = set()
        self.assertEqual(rc_sessions.stop("proj"), ("stopped", None))
        self.assertIn((222, signal.SIGTERM), self.killed)
        self.assertEqual(rc_sessions.stop("nomatch"), ("idle", None))  # nothing there

    def test_desk_projects_maps_added_root_cwd_to_label(self):
        base = os.path.dirname(rc_config.PARENT)
        media = os.path.realpath(os.path.join(base, "media"))
        os.makedirs(os.path.join(media, "movie"))
        Path(rc_config.ROOTS_FILE).write_text(json.dumps([media]))
        self.desk = {"111": desk(os.path.join(media, "movie"))}
        self.assertEqual(rc_desk.desk_projects(), ["media/movie"])

    def test_desk_projects_maps_grouped_project_to_group_name(self):
        # a desk claude inside a category maps to "group/name" (matching projects()), else the
        # badge never matches the launcher list and the desk dot vanishes for grouped projects
        self.addCleanup(setattr, rc_config, "GROUPS", rc_config.GROUPS)
        rc_config.GROUPS = frozenset({"work"})
        self.desk = {
            "111": desk(os.path.join(rc_config.PARENT, "work", "aws")),  # grouped
            "222": desk(os.path.join(rc_config.PARENT, "flat")),  # flat, unchanged
        }
        self.assertEqual(rc_desk.desk_projects(), ["flat", "work/aws"])
        scans = self._scans()
        rc_desk.desk_projects()
        self.assertEqual(self._scans(), scans)

    def test_desk_projects_ttl_expiry_rescans(self):
        rc_config.DESK_TTL = 0.0  # expire immediately: every call must rescan
        rc_desk.desk_projects()
        rc_desk.desk_projects()
        # a frozen deadline check would serve the stale cache
        self.assertEqual(self._scans(), 2)

    def test_desk_stop_graceful_and_clears_cache(self):
        self.desk = {"111": desk(os.path.join(rc_config.PARENT, "proj"))}
        rc_desk.desk_projects()  # a warm cache the stop must invalidate
        self.alive = set()  # dies cleanly on SIGTERM -> no SIGKILL escalation
        self.assertEqual(rc_sessions.desk_stop("proj"), ("stopped", None))
        self.assertIn((111, signal.SIGTERM), self.killed)  # graceful first
        self.assertNotIn((111, signal.SIGKILL), self.killed)
        scans = self._scans()
        rc_desk.desk_projects()
        # badge clears on the next poll: the stop dropped the cache, so this rescans
        # rather than answering "proj" from the warm entry
        self.assertGreater(self._scans(), scans)

    def test_desk_stop_idle_when_nothing_running(self):
        subprocess.run = lambda cmd, **kw: proc(stdout="")
        self.assertEqual(rc_sessions.desk_stop("proj"), ("idle", None))


class RealScanTest(unittest.TestCase):
    """The scan against this machine's own ps and lsof (or /proc): a wrong flag returns
    nothing, which the canned answers above cannot notice."""

    def test_finds_real_sessions_by_kind_and_skips_our_own_child(self):
        with tempfile.TemporaryDirectory() as d, contextlib.ExitStack() as stack:
            root = os.path.realpath(d)
            link = os.path.join(root, "claude")
            os.symlink(shutil.which("bash") or "/bin/bash", link)

            def start(cwd: str, *argv: str) -> None:
                """argv in root/cwd, blocked on `read` until its stdin closes."""
                where = os.path.join(root, cwd)
                os.mkdir(where)
                child = subprocess.Popen(argv, cwd=where, stdin=subprocess.PIPE)
                stack.enter_context(child)

            # sh in between, or the session would be our own child
            via = ("/bin/sh", "-c", '"$0" "$@"; :', link, "-c", "read _")
            start("desk", *via)
            start("remote", *via[:-1], " --remote-control y 2>/dev/null || read _")
            start("ours", link, "-c", "read _")
            want = {("desk", False), ("remote", True)}
            deadline = time.monotonic() + 5
            while time.monotonic() < deadline:
                seen = {
                    (os.path.relpath(cwd, root), rc)
                    for _, cwd, rc in rc_desk._claude_pids()
                    if cwd.startswith(root + os.sep)
                }
                if seen == want:
                    break
                time.sleep(0.05)
            self.assertEqual(seen, want)

    def test_output_that_is_not_utf8_does_not_raise(self):
        self.assertEqual(rc_desk._run(["printf", r"\377"]), "\ufffd")


if __name__ == "__main__":
    unittest.main()
