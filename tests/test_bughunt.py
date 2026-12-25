"""Defects the 2026-12-25 bug hunt reproduced in the launcher, each pinned at the behaviour a
caller sees."""

import contextlib
import io
import json
import os
import subprocess
import sys
import tempfile
import threading
import time
import unittest
from pathlib import Path
from unittest import mock

import rc_config
import rc_desk
import rc_git
import rc_page
import rc_sessions
import rc_settings
import rc_share
import rc_tmux

from tests._harness import (
    launched_command,
    MockedToolsCase,
    ServerCase,
    desk,
    env,
    proc,
    spawn_ok,
)
from tests.contract.world import TALKING_ABOUT_DIALOGS

RUN = subprocess.run  # which MockedToolsCase replaces


NO_REPO = "fatal: not a git repository"


class KindOfSessionTest(unittest.TestCase):
    def test_only_an_option_or_the_subcommand_makes_a_session_remote(self):
        remote = (
            "claude --remote-control",
            "/bin/sh /opt/bin/claude --model m --continue --remote-control host/proj",
            "claude --model m --continue --remote-control host/proj",
            "claude --remote-control=name",
            "claude --rc",
            "claude --continue --rc",
            "claude remote-control",
            "claude --dangerously-skip-permissions remote-control",
            "claude --model m --continue --fork-session --remote-control host/proj",
            "claude --model=opus remote-control --name x",
            "/x/claude --model m remote-control --name host/proj --spawn worktree",
        )
        at_the_desk = (
            "claude",
            "claude --continue",
            "claude fix the remote-control page",
            "/bin/sh /opt/bin/claude fix the remote-control page",
            "claude explain what --remote-control does",
            "claude --model m why does remote-control stop",
            "claude remote-control stops too early",
            "claude --continue document the --rc flag",
            "claude --verbose explain --rc",
            "claude --dangerously-skip-permissions explain what --remote-control does",
            "claude -- --rc",
            "claude --name rc",
            "claude --name remote-control --continue",
            "claude --system-prompt remote-control",
            "claude --system-prompt=describe remote-control",
            "claude --system-prompt=describe --rc",
            "claude --system-prompt=use -c remote-control",
            "claude --name --rc",
            "claude rc - explain this file",
            "claude -c remote-control -- what is it",
        )
        for command in remote:
            self.assertTrue(rc_desk._is_remote(command), command)
        for command in at_the_desk:
            self.assertFalse(rc_desk._is_remote(command), command)

    def test_a_plain_stop_leaves_a_desk_session_that_mentions_remote_control(self):
        root = os.path.join(rc_config.PARENT, "proj")
        case = MockedToolsCase()
        case.setUp()
        self.addCleanup(case.doCleanups)
        root = os.path.join(rc_config.PARENT, "proj")
        case.desk = {"7": desk(root, command="claude fix the remote-control page")}
        case.responses = {"has-session": proc(returncode=1)}
        self.assertEqual(rc_sessions.stop("proj"), ("idle", None))
        self.assertEqual(case.killed, [])


class LaunchTest(MockedToolsCase):
    def setUp(self):
        super().setUp()
        rc_settings.RESUME, rc_settings.SPAWN = "off", "same-dir"
        rc_sessions.STATE_DIR = Path(self.tmp, "state")
        rc_sessions.STATE_DIR.mkdir()

    def _state(self, name, project, state="working"):
        f = rc_sessions.STATE_DIR / f"{name}.json"
        f.write_text(
            json.dumps({"state": state, "project": project, "ts": time.time()})
        )
        return f

    def test_a_thread_that_shows_a_dialogs_text_is_not_a_dialog(self):
        # it was killed, and a fresh thread took its place
        self.responses = spawn_ok() | {
            "capture-pane": proc(stdout=TALKING_ABOUT_DIALOGS)
        }
        self.assertEqual(rc_sessions.launch("proj"), ("launched", None))
        self.assertFalse(any("send-keys" in c for c in self._cmds()))

    def test_a_session_that_dies_after_the_first_look_is_not_launched(self):
        # its dead pane was kept, and counted as a live session for good
        looks = iter(["0\n", "1\n"])
        answer = self._run

        def run(cmd, **kw):
            if "#{pane_dead}" in cmd:
                self.calls.append(cmd)
                return proc(stdout=next(looks))
            return answer(cmd, **kw)

        self.responses = spawn_ok() | {"capture-pane": proc(stdout="boom\n")}
        subprocess.run = run
        self.assertEqual(rc_sessions.launch("proj"), ("failed", "boom"))
        self.assertTrue(any("kill-session" in c for c in self._cmds()))

    def test_the_command_reaches_the_shell_as_it_is(self):
        self.responses = spawn_ok()
        rc_sessions.launch("proj", "claude-opus-5-5[1m]")
        started = next(c for c in self.calls if "new-session" in c)
        self.assertIn("--model 'claude-opus-5-5[1m]' ", launched_command(started))

    def test_a_launch_forgets_what_a_crashed_session_said(self):
        old, other = self._state("old", "proj"), self._state("other", "elsewhere")
        Path(rc_sessions.STATE_DIR, "odd.json").write_text("[]")
        self.responses = spawn_ok()
        self.assertEqual(rc_sessions.launch("proj"), ("launched", None))
        self.assertFalse(old.exists())
        self.assertTrue(other.exists())

    def test_a_stop_forgets_too_and_an_already_live_session_keeps_its_state(self):
        old = self._state("old", "proj")
        self.assertEqual(rc_sessions.launch("proj"), ("already", "tmux"))
        self.assertTrue(old.exists())
        with mock.patch.object(rc_tmux, "graceful_stop", return_value=True):
            self.assertEqual(rc_sessions.stop("proj"), ("stopped", None))
        self.assertFalse(old.exists())

    def test_a_stop_waits_for_a_launch_of_the_same_project(self):
        # it answered "stopped" while the launch went on to report a session that was gone
        order, starting = [], threading.Event()

        def spawn(*_):
            starting.set()
            threading.Event().wait(0.2)
            order.append("launched")
            return ""

        with (
            mock.patch.object(rc_sessions, "_spawn", spawn),
            mock.patch.object(rc_tmux, "has_session", lambda s: bool(order)),
            mock.patch.object(
                rc_tmux,
                "graceful_stop",
                lambda *a, **k: order.append("stopped") or True,
            ),
        ):
            t = threading.Thread(target=rc_sessions.launch, args=("proj",))
            t.start()
            self.assertTrue(starting.wait(5))
            self.assertEqual(rc_sessions.stop("proj"), ("stopped", None))
            t.join(5)
        self.assertEqual(order, ["launched", "stopped"])

    def test_a_long_error_is_read_as_one_line_and_a_name_is_not_a_login_problem(self):
        self.responses = {"capture-pane": proc(stdout="no such dir: /p/authors-site\n")}
        self.assertEqual(
            rc_sessions.death_reason("rc-proj"), "no such dir: /p/authors-site"
        )
        self.assertIn("-pJS", self.calls[-1])  # -J joins what the 80 columns wrapped
        for text in (
            "Unauthorized",
            "OAuth token expired",
            "Please log in",
            "not authenticated",
        ):
            self.responses = {"capture-pane": proc(stdout=f"Error: {text}\n")}
            self.assertIn("login expired", rc_sessions.death_reason("rc-proj"), text)

    def test_trust_flags_of_two_first_launches_both_land(self):
        for name in ("a", "b"):
            os.makedirs(os.path.join(rc_config.PARENT, name))
        both = threading.Barrier(2, timeout=0.3)
        read = Path.read_text

        def slow(path, *a, **k):
            text = read(path, *a, **k)
            if str(path) == rc_config.CLAUDE_JSON:
                try:
                    both.wait()
                except threading.BrokenBarrierError:
                    pass
            return text

        with mock.patch.object(Path, "read_text", slow):
            ts = [
                threading.Thread(target=rc_sessions.ensure_trusted, args=(n,))
                for n in ("a", "b")
            ]
            [t.start() for t in ts]
            [t.join(5) for t in ts]
        got = json.loads(Path(rc_config.CLAUDE_JSON).read_text())["projects"]
        self.assertEqual({os.path.basename(p) for p in got}, {"a", "b"})

    def test_an_odd_claude_json_is_left_alone(self):
        for raw in (b"[]", b"\xff\xfe", b'{"projects": []}'):
            Path(rc_config.CLAUDE_JSON).write_bytes(raw)
            rc_sessions.ensure_trusted("proj")
            self.assertEqual(Path(rc_config.CLAUDE_JSON).read_bytes(), raw)

    def test_a_linked_claude_json_stays_a_link(self):
        kept = Path(self.tmp, "dotfiles.json")
        kept.write_text("{}")
        os.unlink(rc_config.CLAUDE_JSON)
        os.symlink(kept, rc_config.CLAUDE_JSON)
        rc_sessions.ensure_trusted("proj")
        self.assertEqual(os.readlink(rc_config.CLAUDE_JSON), str(kept))
        self.assertIn("projects", json.loads(kept.read_text()))

    def test_a_state_file_with_an_odd_project_does_not_break_the_page(self):
        self._state("odd", ["a", "list"])
        self._state("good", "proj")
        self.assertEqual(rc_sessions.session_states(), {"proj": "working"})

    def test_a_checkpoint_that_was_not_made_is_not_reported(self):
        env(self, RC_SNAPSHOT="1")
        self.responses = {
            "stash create": proc(stdout="abc123\n"),
            "update-ref": proc(returncode=128, stderr="no space left"),
        }
        with mock.patch.object(rc_config, "log_event") as log:
            self.assertIsNone(rc_git.snapshot("proj"))
        self.assertIn("no space left", log.call_args.args[2])

    def test_a_checkpoint_that_git_refuses_is_logged(self):
        env(self, RC_SNAPSHOT="1")
        owner = "fatal: detected dubious ownership"
        for refused, says in (
            # where git itself says it
            ({"stash create": proc(returncode=1, stdout="f: needs merge\n")}, "merge"),
            ({"stash create": proc(returncode=1, stderr="index.lock")}, "index.lock"),
            ({"rev-parse": proc(returncode=128, stderr=owner)}, "dubious"),
            # a worktree whose repository is gone
            ({"rev-parse": proc(returncode=128, stderr=NO_REPO + ": /x/.git")}, "/x"),
            ({"stash create": proc(returncode=1, stderr=NO_REPO)}, "not a"),
        ):
            self.responses = refused
            with mock.patch.object(rc_config, "log_event") as log:
                self.assertIsNone(rc_git.snapshot("proj"))
            self.assertIn(says, log.call_args.args[2])
        self.assertFalse([c for c in self.calls if "update-ref" in c])
        none = NO_REPO + " (or any of the parent directories): .git"
        self.responses = {"rev-parse": proc(returncode=128, stderr=none)}
        with mock.patch.object(rc_config, "log_event") as log:
            self.assertIsNone(rc_git.snapshot("proj"))
            log.assert_not_called()
            # git says the same of a folder whose .git is damaged
            Path(rc_config.project_dir("proj"), ".git").mkdir(parents=True)
            self.assertIsNone(rc_git.snapshot("proj"))
            log.assert_called_once()

    def test_a_git_that_hangs_does_not_hold_the_launch_and_the_stop_behind_it(self):
        env(self, RC_SNAPSHOT="1")
        git = Path(self.tmp, "git")
        git.write_text("#!/bin/sh\nexec sleep 2\n")
        git.chmod(0o755)
        subprocess.run = RUN
        with (
            mock.patch.object(rc_config, "GIT", str(git)),
            mock.patch.object(rc_git, "_SNAP_WAIT", 0.2),
            mock.patch.object(rc_config, "log_event") as log,
        ):
            self.assertIsNone(rc_git.snapshot("proj"))
        self.assertIn("timed out", log.call_args.args[2])

    def test_a_folder_deleted_during_the_launch_is_a_failure_and_no_crash(self):
        gone = os.path.join(rc_config.PARENT, "proj")
        subprocess.run = RUN
        with contextlib.redirect_stderr(io.StringIO()) as err:
            os.rmdir(gone)
            self.assertFalse(rc_tmux.new_session(gone, "-s", "rc-proj"))
        self.assertIn("proj", err.getvalue())

    def test_a_new_project_shows_its_branch_at_once(self):
        self.responses = {"status": proc(stdout="# branch.head main\n")}
        self.assertEqual(rc_git.git_states(["fresh"]), {})  # a poll before its repo
        with mock.patch.object(rc_git, "init", lambda p: os.mkdir(f"{p}/.git")):
            self.assertEqual(rc_sessions.create("fresh"), ("created", None))
        self.assertEqual(rc_git.git_states(["fresh"])["fresh"]["b"], "main")

    def test_a_config_whose_folder_takes_no_new_file_still_launches(self):
        locked = Path(self.tmp, "locked")
        locked.mkdir()
        (locked / "claude.json").write_text("{}")
        os.unlink(rc_config.CLAUDE_JSON)
        os.symlink(locked / "claude.json", rc_config.CLAUDE_JSON)
        with mock.patch.object(tempfile, "mkstemp", side_effect=PermissionError("no")):
            rc_sessions.ensure_trusted("proj")

    def test_a_session_of_another_shape_is_not_listed(self):
        names = "rc-proj\nrc-grp+sub\nrc-<img src=x>\nrc-\nother\n"
        self.responses = {"list-sessions": proc(stdout=names)}
        self.assertEqual(rc_tmux.running(), {"proj", "grp/sub"})

    def test_a_pane_someone_split_is_alive_while_one_half_is(self):
        self.responses = {"pane_dead": proc(stdout="0\n1\n")}
        self.assertFalse(rc_sessions._pane_dead("rc-proj"))
        self.responses = {"pane_dead": proc(stdout="1\n1\n")}
        self.assertTrue(rc_sessions._pane_dead("rc-proj"))

    def test_the_question_it_is_stuck_at_is_the_dialogs_and_not_the_threads(self):
        thread = "".join(f"line {n}\n" for n in range(9))
        dialog = "Trust it?\n1. a\n2. b\n3. c\n4. d\n5. e\n6. f\nEnter to confirm\n"
        self.responses = {"capture-pane": proc(stdout=thread + dialog)}
        self.assertIn("prompt: Trust it?", rc_sessions._settle_prompt("rc-proj", "p"))


class RootsTest(MockedToolsCase):
    def _dir(self, name):
        path = os.path.realpath(os.path.join(self.tmp, name))
        os.makedirs(path)
        return path

    def test_two_roots_added_at_once_both_land(self):
        a, b = self._dir("a"), self._dir("b")
        both = threading.Barrier(2, timeout=0.3)
        replace = os.replace

        def slow(src, dst):
            try:
                both.wait()
            except threading.BrokenBarrierError:
                pass
            replace(src, dst)

        with mock.patch.object(os, "replace", slow):
            ts = [
                threading.Thread(target=rc_config.add_root, args=(p,)) for p in (a, b)
            ]
            [t.start() for t in ts]
            [t.join(5) for t in ts]
        self.assertEqual(sorted(json.loads(rc_config.ROOTS_FILE.read_text())), [a, b])

    def test_a_roots_file_that_does_not_parse_is_not_written_over(self):
        rc_config.ROOTS_FILE.write_text('["/one", "/two",]')
        status, reason = rc_config.add_root(self._dir("a"))
        self.assertEqual(status, "failed")
        self.assertIn("roots.json", reason or "")
        self.assertEqual(rc_config.ROOTS_FILE.read_text(), '["/one", "/two",]')

    def test_a_roots_file_with_nothing_in_it_is_an_empty_list(self):
        rc_config.ROOTS_FILE.write_text("\n")
        self.assertEqual(rc_config.add_root(self._dir("a")), ("added", None))
        rc_config.ROOTS_FILE.write_text("null")  # what it holds is not known
        self.assertEqual(rc_config.add_root(self._dir("b"))[0], "failed")

    def test_a_linked_roots_file_stays_a_link(self):
        kept = Path(self.tmp, "kept.json")  # not there yet
        os.symlink(kept, rc_config.ROOTS_FILE)
        self.assertEqual(rc_config.add_root(self._dir("a"))[0], "added")
        self.assertEqual(os.readlink(rc_config.ROOTS_FILE), str(kept))
        self.assertEqual(len(json.loads(kept.read_text())), 1)

    def test_a_pipe_is_no_root_and_blocks_nothing(self):
        pipe = os.path.join(self.tmp, "pipe")
        os.mkfifo(pipe)
        done = []
        call = threading.Thread(
            target=lambda: done.append(rc_config.add_root(pipe)), daemon=True
        )
        call.start()
        call.join(5)
        self.assertEqual([status for status, _ in done], ["badpath"])

    def test_a_project_cannot_take_a_roots_label_in_any_case(self):
        rc_config.ROOTS_FILE.write_text(json.dumps(["/not/mounted/Media"]))
        for name in ("Media", "media"):
            self.assertEqual(rc_sessions.create(name)[0], "badname", name)

    def test_a_roots_file_that_is_not_text_adds_nothing_and_breaks_nothing(self):
        rc_config.ROOTS_FILE.write_bytes(b"\xff\xfe")
        self.assertEqual(rc_config.extra_roots(), {})

    @unittest.skipUnless(sys.platform == "darwin", "needs a case-insensitive disk")
    def test_a_root_typed_in_another_case_is_stored_as_the_disk_has_it(self):
        # a session's folder is read back in the disk's own case, so a root kept as typed
        # matched none of them, and a second session started beside a live one
        real = self._dir("Media")
        if not os.path.isdir(real.replace("Media", "mEDIA")):
            self.skipTest("this disk tells cases apart")
        self.assertEqual(rc_config.add_root(real.replace("Media", "mEDIA"))[0], "added")
        self.assertEqual(rc_config.extra_roots(), {"Media": real})


class PageTest(unittest.TestCase):
    page = rc_page.PAGE

    def test_every_action_ends_by_letting_the_next_poll_through(self):
        for name in (
            "go(n)",
            "stopSess(n,kind)",
            "createProj(n)",
            "setToggle(name,on)",
        ):
            body = self.page.split(f"async function {name}{{")[1].split("\n}")[0]
            self.assertIn("finally{LASTPOLL='';}", body, name)


class ServedTest(ServerCase):
    def test_a_file_that_could_not_be_stored_does_not_read_as_stored(self):
        body, who = b"x" * 100, {"X-Rc-Id": "100-1"}
        with mock.patch.object(os, "replace", side_effect=PermissionError("no")):
            status, _, _ = self.req("PUT", "/files/a.bin", body, who)
        self.assertEqual(status, 500)
        _, head, _ = self.req("HEAD", "/files/a.bin", headers=who)
        self.assertEqual(head["x-rc-have"], "99")  # 100 told the client it was done
        last = who | {"X-Rc-Offset": "99", "X-Rc-Total": "100"}
        status, _, _ = self.req("PUT", "/files/a.bin", b"x", last)
        self.assertEqual((status, Path(self.share, "a.bin").read_bytes()), (200, body))

    def test_a_part_that_became_a_link_leaves_the_file_behind_it_alone(self):
        other = Path(self.share).parent / "other.txt"
        other.write_text("hello")
        self.addCleanup(other.unlink)
        part = Path(self.share, "a.rcpart")
        part.symlink_to(other)
        with (
            mock.patch.object(os, "replace", side_effect=PermissionError("no")),
            self.assertRaises(PermissionError),
        ):
            rc_share.finalize(str(part), str(Path(self.share, "a")))
        self.assertEqual(other.read_text(), "hello")

    def test_the_session_of_a_deleted_project_can_be_stopped(self):
        with (
            mock.patch.object(rc_config, "projects", return_value=[]),
            mock.patch.object(rc_tmux, "running", return_value={"gone"}),
            mock.patch.object(rc_sessions, "stop", return_value=("stopped", None)),
        ):
            _, _, body = self.req("GET", "/stop?proj=gone&json=1")
            self.assertEqual(json.loads(body)["status"], "stopped")
            self.assertEqual(self.req("GET", "/launch?proj=gone&json=1")[0], 404)

    def test_a_date_no_calendar_has_does_not_break_the_listing(self):
        f = Path(self.share, "old.txt")
        f.write_text("x")
        stat = os.stat(f)
        odd = mock.Mock(st_mode=stat.st_mode, st_size=1, st_mtime=1e15)
        with mock.patch.object(rc_share.os, "stat", return_value=odd):
            self.assertIn("old.txt", rc_share.rows_html(self.share, ""))

    def test_an_error_after_100_continue_is_still_a_500(self):
        import socket

        with (
            mock.patch.object(rc_share, "part_paths", side_effect=RuntimeError("bug")),
            socket.create_connection(("127.0.0.1", self.port), timeout=5) as s,
        ):
            s.sendall(
                b"PUT /files/a HTTP/1.1\r\nHost: x\r\nContent-Length: 1\r\n"
                b"Expect: 100-continue\r\n"
                + f"Cookie: rc_token={rc_config.TOKEN}\r\n\r\n".encode()
            )
            got = b""
            while chunk := s.recv(4096):
                got += chunk
        self.assertIn(b"100 Continue", got)
        self.assertIn(b" 500 ", got)


if __name__ == "__main__":
    unittest.main()
