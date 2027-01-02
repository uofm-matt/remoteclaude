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

from tests._harness import ServerCase, env, restore_globals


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


class ActionsFromAnotherOrigin(ServerCase):
    ACTIONS = (
        "/launch?proj=alpha",
        "/stop?proj=alpha",
        "/create?proj=zzz",
        "/addroot?path=/tmp",
        "/settings?name=fork&on=1",
    )

    def test_refused(self):
        for headers in (
            {"Sec-Fetch-Site": "same-site"},
            {"Sec-Fetch-Site": "cross-site"},
            {"Origin": "http://localhost:3000"},
        ):
            for path in self.ACTIONS:
                with self.subTest(path=path, headers=headers):
                    self.assertEqual(self.req("GET", path, headers=headers)[0], 403)

    def test_our_own_page_and_curl_are_not(self):
        host = f"127.0.0.1:{self.port}"
        for headers in (
            {},
            {"Sec-Fetch-Site": "same-origin"},
            {"Sec-Fetch-Site": "none"},
            {"Origin": f"http://{host}"},
        ):
            with self.subTest(headers=headers):
                got = self.req("GET", "/settings?name=nope", headers=headers)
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
