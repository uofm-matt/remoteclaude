"""Gaps found by comparing with a fork: a repo's config running commands, an action asked
for by a page on another port, and a headless claude taken for a session at the desk."""

import os
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest import mock

import rc_config
import rc_desk
import rc_git
import rc_page
import rc_tmux

from tests._harness import TOKEN, ServerCase, env, restore_globals


class RepoConfigRunsNothing(unittest.TestCase):
    def setUp(self):
        restore_globals(self)
        tmp = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, tmp, ignore_errors=True)
        rc_config.PARENT = os.path.join(tmp, "projects")
        rc_config.log_event = lambda *a: None
        self.repo = os.path.join(rc_config.PARENT, "repo")
        os.makedirs(self.repo)
        self.ran = os.path.join(tmp, "ran")
        env(self, GIT_AUTHOR_NAME="t", GIT_AUTHOR_EMAIL="t@t", GIT_COMMITTER_NAME="t")
        env(self, GIT_COMMITTER_EMAIL="t@t", RC_SNAPSHOT="1")
        self.git("init", "-q")
        Path(self.repo, "f").write_text("a")
        self.git("add", "f")
        self.git("commit", "-q", "-m", "init")

    def git(self, *args):
        subprocess.run(["git", "-C", self.repo, *args], check=True, capture_output=True)

    def touch(self):
        """Make git read f again: a changed time stamp is what sends it to the filters."""
        os.utime(os.path.join(self.repo, "f"), (1, 1))

    def command(self):
        return f"touch {self.ran}; cat"

    def filtered(self, key="clean"):
        Path(self.repo, ".git/info/attributes").write_text("f filter=x.y=z\n")
        self.git("config", f"filter.x.y=z.{key}", self.command())
        self.touch()

    def test_status_runs_no_fsmonitor(self):
        self.git("config", "core.fsmonitor", f"touch {self.ran}; false")
        self.assertIsNotNone(rc_git._git_state("repo"))
        self.assertFalse(os.path.exists(self.ran))

    def test_status_runs_no_filter_of_the_repo(self):
        for key in ("clean", "process"):
            with self.subTest(key=key):
                self.filtered(key)
                self.assertIsNotNone(rc_git._git_state("repo"))
                self.assertFalse(os.path.exists(self.ran))

    def test_status_runs_no_filter_from_an_included_file(self):
        Path(self.repo, ".git/more").write_text(
            f'[filter "x"]\n\tclean = "{self.command()}"\n'
        )
        self.git("config", "include.path", "more")
        Path(self.repo, ".git/info/attributes").write_text("f filter=x\n")
        self.touch()
        rc_git._git_state("repo")
        self.assertFalse(os.path.exists(self.ran))

    def test_snapshot_runs_no_hook(self):
        hook = Path(self.repo, ".git/hooks/reference-transaction")
        hook.write_text(f"#!/bin/sh\ntouch {self.ran}\n")
        hook.chmod(0o755)
        Path(self.repo, "f").write_text("changed")
        self.assertIsNotNone(rc_git.snapshot("repo"))
        self.assertFalse(os.path.exists(self.ran))

    def test_no_snapshot_of_a_repo_with_filters_of_its_own(self):
        # unfiltered content would be stored: plaintext of git-crypt, the bytes of LFS
        self.filtered()
        Path(self.repo, "f").write_text("changed")
        with mock.patch.object(rc_config, "log_event") as log:
            self.assertIsNone(rc_git.snapshot("repo"))
        self.assertIn("filter", log.call_args.args[2])
        self.assertFalse(os.path.exists(self.ran))

    def test_git_is_not_run_when_its_config_cannot_be_read(self):
        # an older git, or one that fails once: which filters to switch off is then unknown
        self.filtered()
        shim = os.path.join(rc_config.PARENT, "git-shim")
        said = 'case "$*" in *--show-scope*) exit 129;; esac'
        Path(shim).write_text(f'#!/bin/sh\n{said}\nexec {rc_config.GIT} "$@"\n')
        os.chmod(shim, 0o755)
        rc_config.GIT = shim
        self.assertIsNone(rc_git._git_state("repo"))
        self.assertIsNone(rc_git.snapshot("repo"))
        self.assertFalse(os.path.exists(self.ran))

    def test_git_that_ignores_the_overrides_is_not_run(self):
        self.filtered()  # git before 2.31 reads no GIT_CONFIG_COUNT
        shim = os.path.join(rc_config.PARENT, "old-git")
        said = 'case "$1" in version) echo git version 2.30.2; exit;; esac'
        old = f'#!/bin/sh\n{said}\nunset GIT_CONFIG_COUNT\nexec {rc_config.GIT} "$@"\n'
        Path(shim).write_text(old)
        os.chmod(shim, 0o755)
        rc_config.GIT = shim
        self.assertIsNone(rc_git._git_state("repo"))
        self.assertIsNone(rc_git.snapshot("repo"))
        self.assertFalse(os.path.exists(self.ran))

    def test_no_snapshot_when_the_submodules_cannot_be_listed(self):
        shim = os.path.join(rc_config.PARENT, "no-list")
        said = 'case "$*" in *ls-files*) exit 128;; esac'
        Path(shim).write_text(f'#!/bin/sh\n{said}\nexec {rc_config.GIT} "$@"\n')
        os.chmod(shim, 0o755)
        rc_config.GIT = shim
        Path(self.repo, "f").write_text("changed")
        self.assertIsNone(rc_git.snapshot("repo"))

    def test_a_git_whose_version_cannot_be_told_is_not_run(self):
        self.filtered()
        shim = os.path.join(rc_config.PARENT, "mute-git")
        for number, answer in enumerate(("exit 1", "echo welcome; exit", "exit")):
            with self.subTest(answer=answer):
                said = f'case "$1" in version) {answer};; esac'
                path = f"{shim}{number}"
                Path(path).write_text(f'#!/bin/sh\n{said}\nexec {rc_config.GIT} "$@"\n')
                os.chmod(path, 0o755)
                was, rc_config.GIT = rc_config.GIT, path
                self.assertIsNone(rc_git._git_state("repo"))
                rc_config.GIT = was
        self.assertFalse(os.path.exists(self.ran))

    def submodule_with_a_filter(self):
        inner = os.path.join(rc_config.PARENT, "inner")
        shutil.copytree(self.repo, inner)
        self.git(
            "-c", "protocol.file.allow=always", "submodule", "add", "-q", inner, "s"
        )
        self.git("commit", "-q", "-m", "sub")
        sub = os.path.join(self.repo, "s")
        clean = ("config", "filter.z.clean", self.command())
        subprocess.run(["git", "-C", sub, *clean], check=True)
        Path(self.repo, ".git/modules/s/info").mkdir(exist_ok=True)
        Path(self.repo, ".git/modules/s/info/attributes").write_text("f filter=z\n")
        os.utime(os.path.join(sub, "f"), (1, 1))
        Path(self.repo, "f").write_text("changed")

    def test_a_submodule_is_seen_when_paths_are_taken_literally(self):
        self.submodule_with_a_filter()
        env(self, GIT_LITERAL_PATHSPECS="1")
        self.assertIsNone(rc_git.snapshot("repo"))
        self.assertFalse(os.path.exists(self.ran))

    def test_a_submodule_whose_removal_is_staged_counts(self):
        self.submodule_with_a_filter()
        self.git("rm", "-q", "--cached", "s")
        Path(self.ran).unlink(missing_ok=True)  # the removal itself looks inside
        self.assertIsNone(rc_git.snapshot("repo"))
        self.assertFalse(os.path.exists(self.ran))

    def test_status_runs_no_filter_whose_name_is_not_utf8(self):
        with Path(self.repo, ".git/config").open("ab") as f:
            f.write(b'[filter "x\xff"]\n\tclean = "' + self.command().encode() + b'"\n')
        Path(self.repo, ".git/info/attributes").write_bytes(b"f filter=x\xff\n")
        self.touch()
        rc_git._git_state("repo")
        self.assertFalse(os.path.exists(self.ran))

    def test_a_partial_clone_fetches_nothing(self):
        self.git("config", "uploadpack.allowFilter", "true")
        Path(self.repo, "f").write_text("line\n" * 40)
        self.git("commit", "-q", "-a", "-m", "long")
        clone = os.path.join(rc_config.PARENT, "clone")
        url = f"file://{self.repo}"
        subprocess.run(
            ["git", "clone", "-q", "--filter=blob:none", "--no-checkout", url, clone],
            check=True,
            capture_output=True,
        )
        self.repo = clone
        self.git("read-tree", "HEAD")
        Path(clone, "g").write_text("line\n" * 39 + "edit\n")
        self.git("add", "g")
        self.git("rm", "-q", "--cached", "f")  # a rename to score, so f is wanted
        self.git("config", "remote.origin.uploadpack", f"touch {self.ran}; false")
        self.git("config", "protocol.file.allow", "always")
        rc_git._git_state("clone")
        self.assertFalse(os.path.exists(self.ran))

    def test_snapshot_runs_no_hook_named_in_the_config(self):
        # git 2.54 and newer run these, whatever core.hooksPath says
        self.git("config", "hook.x.command", f"touch {self.ran}")
        self.git("config", "hook.x.event", "reference-transaction")
        Path(self.repo, "f").write_text("changed")
        self.assertIsNotNone(rc_git.snapshot("repo"))
        self.assertFalse(os.path.exists(self.ran))

    def test_no_snapshot_when_a_submodule_has_a_filter(self):
        inner = os.path.join(rc_config.PARENT, "inner")
        shutil.copytree(self.repo, inner)
        add = ("-c", "protocol.file.allow=always", "submodule", "add", "-q", inner, "s")
        self.git(*add)
        self.git("commit", "-q", "-m", "sub")
        sub = os.path.join(self.repo, "s")
        clean = ("config", "filter.z.clean", self.command())
        subprocess.run(["git", "-C", sub, *clean], check=True)
        Path(self.repo, ".git/modules/s/info").mkdir(exist_ok=True)
        Path(self.repo, ".git/modules/s/info/attributes").write_text("f filter=z\n")
        os.utime(os.path.join(sub, "f"), (1, 1))
        Path(self.repo, "f").write_text("changed")
        self.assertIsNone(rc_git.snapshot("repo"))
        self.assertFalse(os.path.exists(self.ran))


class ThePageSaysItIsThePage(unittest.TestCase):
    def test_every_action_goes_out_with_the_header(self):
        page = rc_page.PAGE
        self.assertIn("'X-RC-Page'", page)
        for path in ("launch", "stop", "create", "addroot", "settings"):
            self.assertIn(f"act('/{path}?", page)
            self.assertNotIn(f"fetch('/{path}", page)


class ServerTestsStayInTempDirs(ServerCase):
    def test_a_request_that_gets_through_reaches_nothing_real(self):
        tmp = os.path.realpath(tempfile.gettempdir())
        for path in (
            rc_config.PARENT,
            rc_config.CLAUDE_JSON,
            rc_config.CLAUDE_PROJECTS,
        ):
            self.assertTrue(os.path.realpath(path).startswith(tmp), path)
        self.assertFalse(os.path.exists(rc_tmux.TMUX), rc_tmux.TMUX)


class ActionsFromAnotherOrigin(ServerCase):
    ACTIONS = (
        "/launch?proj=alpha",
        "/stop?proj=alpha",
        "/create?proj=zzz",
        "/addroot?path=/tmp",
        "/settings?name=fork&on=1",
    )

    def test_the_cookie_alone_does_nothing(self):
        # what a page on another port can send: over plain HTTP on a LAN a browser adds
        # neither Origin nor Sec-Fetch-Site to an image or a navigation
        for path in self.ACTIONS:
            bare = {"X-RC-Page": ""}
            for headers in (bare, bare | {"Referer": "http://127.0.0.1:3000/"}):
                with self.subTest(path=path, headers=headers):
                    self.assertEqual(self.req("GET", path, headers=headers)[0], 403)
            with self.subTest(path=path, token="wrong"):
                got = self.req("GET", path + "&token=wrong", headers=bare)
                self.assertEqual(got[0], 403)

    def test_our_page_and_a_token_in_the_address_are_let_through(self):
        got = self.req("GET", "/settings?name=nope")
        self.assertEqual(got[0], 200)
        got = self.req("GET", f"/settings?name=nope&token={TOKEN}", cookie=False)
        self.assertEqual(got[0], 200)


class HeadlessClaude(unittest.TestCase):
    def test_print_mode_is_no_session(self):
        for command in (
            "claude -p summarize",
            "/x/claude --model m --print do it",
            "claude --output-format json -p x",
            "claude --dangerously-skip-permissions -p x",
        ):
            with self.subTest(command=command):
                self.assertTrue(rc_desk._is_headless(command))

    def test_a_prompt_that_mentions_it_is_a_session(self):
        for command in (
            "claude",
            "claude --continue",
            "claude explain the -p flag",
            "claude --append-system-prompt use -p",
        ):
            with self.subTest(command=command):
                self.assertFalse(rc_desk._is_headless(command))
