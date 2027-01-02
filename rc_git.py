"""git state for the launcher page: branch + dirty per project, and the opt-in snapshot.

The phone shows these before you tap Launch — same-dir lands a remote turn on the very
tree you edit locally — so both calls are bounded (a timeout on status, a TTL cache in
front of it) rather than allowed to hold a page worker.
"""

import contextlib
import re
import functools
import os
import subprocess
import time
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

import rc_config as cfg


# git runs in every project folder on a /status poll, outside any claude permission prompt,
# so nothing that a repo's own config names may run then
_NO_EXEC = (
    ("core.fsmonitor", ""),
    ("core.hooksPath", os.devnull),
    ("commit.gpgSign", "false"),
    ("submodule.recurse", "false"),
)


@functools.cache
def _require_git(git: str) -> None:
    """Raises unless git says it is 2.31 or newer: an older one reads no GIT_CONFIG_COUNT, so
    it would run what it was told not to. A refusal is not cached."""
    argv = [git, "version"]
    got = subprocess.run(
        argv, capture_output=True, text=True, errors="replace", timeout=_SNAP_WAIT
    )
    found = re.match(r"git version (\d+)\.(\d+)", got.stdout)
    if got.returncode or not found or (int(found[1]), int(found[2])) < (2, 31):
        said = "git 2.31 or newer is needed"
        raise subprocess.CalledProcessError(got.returncode or 1, argv, "", said)


def _own_names(path: str, timeout: float | None) -> tuple[list[str], list[str]]:
    """The filters and hooks that path's own config defines, included files too. git runs
    the filters to tell whether a file changed. The user's own (git-lfs as usually installed)
    are left alone. Raises when git cannot say: what to switch off is then unknown."""
    _require_git(cfg.GIT)  # here, because every git call in a project starts here
    got = subprocess.run(
        [cfg.GIT, "-C", path, "config", "--show-scope", "--name-only", "-z"]
        + ["--get-regexp"]
        + [r"^(filter\..*\.(clean|smudge|process)|hook\..*\.(command|event))$"],
        # the C locale: in a UTF-8 one a name that is not UTF-8 does not match
        env=os.environ | {"LC_ALL": "C"},
        capture_output=True,
        timeout=timeout,
    )
    if got.returncode not in (0, 1):  # 1 is "none"
        said = got.stderr.decode(errors="replace")
        raise subprocess.CalledProcessError(got.returncode, got.args, "", said)
    out = got.stdout
    # fsdecode: a name goes back to git byte for byte, or the override misses it
    fields = os.fsdecode(out).split("\0")
    names: dict[str, set[str]] = {"filter": set(), "hook": set()}
    for scope, key in zip(fields[::2], fields[1::2], strict=False):
        if scope in ("local", "worktree"):
            section, rest = key.split(".", 1)
            names[section].add(rest.rsplit(".", 1)[0])
    return sorted(names["filter"]), sorted(names["hook"])


def _quiet_env(filters: list[str], hooks: list[str]) -> dict[str, str]:
    """The environment that overrides those settings. Not -c, which cannot carry a filter
    name with a "=" in it."""
    off = [*_NO_EXEC, *((f"hook.{name}.enabled", "false") for name in hooks)]
    for name in filters:
        off += [
            (f"filter.{name}.{verb}", "") for verb in ("clean", "smudge", "process")
        ]
        off.append((f"filter.{name}.required", "false"))
    # no transport at all: a partial clone fetches what status is missing, by running what
    # its remote's settings name
    env = os.environ | {"GIT_ALLOW_PROTOCOL": "none", "GIT_NO_LAZY_FETCH": "1"}
    env["GIT_LITERAL_PATHSPECS"] = "0"  # or ":/" would name a file
    env |= {"GIT_CONFIG_COUNT": str(len(off))}
    for n, (key, value) in enumerate(off):
        env |= {f"GIT_CONFIG_KEY_{n}": key, f"GIT_CONFIG_VALUE_{n}": value}
    return env


def _git(path: str, *args: str, **kw) -> subprocess.CompletedProcess:
    """A git call against path's work tree, output captured — the git counterpart of
    tmux(). `-C` rather than cwd= so the argv carries its own root, and no OSError
    guard: each caller decides what a missing/failing git means (_git_state drops the
    badge, snapshot declines to checkpoint). --no-optional-locks: `git status` otherwise
    refreshes the index under index.lock, and now that /status polls every repo it would
    race a desk `git add`/`commit` with "Unable to create index.lock"."""
    argv = [cfg.GIT, "--no-optional-locks", "-C", path, *args]
    kw["env"] = _quiet_env(*_own_names(path, kw.get("timeout")))
    # errors=: a branch name or message that is not UTF-8 must not raise out of /status or
    # stop a launch
    return subprocess.run(argv, capture_output=True, text=True, errors="replace", **kw)


def _git_state(proj: str) -> dict | None:
    """{'b': branch, 'd': dirty} for proj's working tree, or None when it isn't a git repo.
    One `git status --porcelain=v2 --branch` yields both: the '# branch.head' header names the
    branch; any non-'#' line (a tracked change or an untracked file) means the tree is dirty."""
    path = cfg.project_dir(proj)
    # Skip the fork when neither this directory nor a parent has a .git, which is where git
    # itself would look: about half of ~/projects is not a repo. os.path, because the
    # Path methods raise on an unreadable directory or a symlink loop before 3.14
    here = Path(os.path.realpath(path))
    if not any(os.path.exists(d / ".git") for d in (here, *here.parents)):
        return None
    try:
        out = _git(
            path,
            "status",
            "--porcelain=v2",
            "--branch",
            "--ignore-submodules=dirty",  # looking inside one would run its config
            timeout=cfg.GIT_STATUS_TIMEOUT,
        )
    except (OSError, subprocess.SubprocessError):
        # git missing under the minimal launchd PATH, or a hung/slow repo (index.lock, slow
        # disk): drop the badge rather than block a page() worker forever. TimeoutExpired is
        # NOT an OSError, so it must be named explicitly.
        return None
    if out.returncode:  # not a work tree (or a git error) — treat as "no git info"
        return None
    lines = out.stdout.splitlines()
    branch = next(
        (
            ln.removeprefix("# branch.head ")
            for ln in lines
            if ln.startswith("# branch.head ")
        ),
        "",
    )
    return {"b": branch, "d": any(ln and not ln.startswith("#") for ln in lines)}


# Cached because the phone re-reads the badges on every page load / pull-to-refresh and
# each miss forks a git; .invalidate() drops every project's entry.
git_state = cfg.ttl_cached(lambda: cfg.GIT_TTL)(_git_state)


def git_states(projs: list[str] | None = None) -> dict[str, dict]:
    """{project: {'b': branch, 'd': dirty}} for every project that is a git repo, so the phone
    can show branch + dirty before you tap Launch — same-dir lands a remote turn on the very
    tree you edit locally, so knowing what's there first pairs with the RC_SNAPSHOT net.
    Fanned out across projects and cached (RC_GIT_TTL) so dozens of repos don't refork git on
    every page load / pull-to-refresh."""
    projs = cfg.projects() if projs is None else projs
    if not projs:
        return {}
    with ThreadPoolExecutor(max_workers=8) as ex:
        return {p: s for p, s in zip(projs, ex.map(git_state, projs), strict=True) if s}


def _filtered_or_nested(path: str) -> bool:
    """Whether a snapshot of path would need a filter: its repo has one of its own, or a
    submodule, where another config applies that is not looked into."""
    if _own_names(path, _SNAP_WAIT)[0]:
        return True
    # the index, and the commit too: a submodule whose removal is staged is still looked at
    return any(
        entry.startswith("160000 ")
        for listing in (
            ("ls-files", "--stage", "-z", "--", ":/"),
            ("ls-tree", "-r", "-z", "--full-tree", "HEAD"),
        )
        for entry in _git(path, *listing, check=True, timeout=_SNAP_WAIT).stdout.split(
            "\0"
        )
    )


def init(path: str) -> None:
    """`git init` for a new project, best-effort: without git the directory and its
    CLAUDE.md still stand and the session launches anyway."""
    with contextlib.suppress(OSError):
        subprocess.run([cfg.GIT, "init", "-q"], cwd=path, capture_output=True)


_SNAP_WAIT = 10  # seconds for each git call of a snapshot


def snapshot(proj: str) -> str | None:
    """Non-destructive git checkpoint before a remote turn can touch the tree.

    Opt-in via RC_SNAPSHOT — same-dir means a phone-driven turn lands on the same
    working tree you edit locally, so this parks the current tree+index as a stash
    commit under refs/rc-snapshots/ (kept off `git stash list`). Recover with
    `git stash apply <ref>`. Returns the ref, or None if off / clean / not a repo.
    """
    if not os.environ.get("RC_SNAPSHOT"):
        return None
    path = cfg.project_dir(proj)

    def git(*args: str) -> str:
        # with a limit: a stalled mount must not hold the launch, and a /stop behind it
        return _git(path, *args, check=True, timeout=_SNAP_WAIT).stdout.strip()

    try:
        git("rev-parse", "--is-inside-work-tree")
        if _filtered_or_nested(path):
            # unfiltered, a snapshot would store git-crypt's plaintext or LFS's bytes
            cfg.log_event(
                "snap", proj, "skipped: the repo has a submodule or a filter of its own"
            )
            return None
        if not (sha := git("stash", "create")):
            return None
        ref = f"refs/rc-snapshots/{proj}/{int(time.time())}"
        git("update-ref", "-m", f"rc-snapshot {proj}", ref, sha)
        return ref
    # git missing under launchd's minimal PATH: launch without a checkpoint. Only that: a
    # full or read-only disk still raises, so a turn never starts on a failed checkpoint
    except FileNotFoundError:
        return None
    except subprocess.TimeoutExpired as e:
        said = str(e)
    except subprocess.CalledProcessError as e:
        plain = "rev-parse" in e.cmd and "not a git repository (or any" in e.stderr
        if plain and not os.path.lexists(
            os.path.join(path, ".git")
        ):  # not a damaged one
            return None
        said = (e.stderr + e.stdout).strip()  # it names a merge's files on stdout
    cfg.log_event("snap", proj, f"failed: {said}")
    return None
