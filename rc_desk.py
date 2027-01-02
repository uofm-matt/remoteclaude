"""Desk (non-remote) claude sessions: find them, badge them, close them.

A resuming remote session would be a second client on the thread a desk session already
holds, which is why the same scan feeds both the launcher's badge and its takeover.
Everything here is a process probe (ps / lsof), so the badge path is TTL-cached and the
probes tolerate a missing binary.
"""

import contextlib
import os
import re
import shutil
import signal
import subprocess
import time
from collections.abc import Iterator

import rc_config as cfg


def _tool(name: str, *fallbacks: str) -> str:
    """Absolute path to a helper binary. The service runs under a minimal
    launchd/systemd PATH that omits /usr/sbin, so a bare 'lsof' isn't found —
    resolve it up front and fall back to the known locations."""
    return shutil.which(name) or next((p for p in fallbacks if os.path.exists(p)), name)


LSOF = _tool("lsof", "/usr/sbin/lsof", "/usr/bin/lsof")
PS = _tool("ps", "/bin/ps", "/usr/bin/ps")


def _run(cmd: list[str]) -> str:
    """stdout of a helper tool, tolerating a missing binary so takeover degrades
    to a no-op instead of aborting the launch it guards."""
    try:
        # errors=: ps lists every process, and one odd name must not raise out of /status
        return subprocess.run(
            cmd, capture_output=True, text=True, errors="replace"
        ).stdout
    except OSError:
        return ""


def _lines(cmd: list[str]) -> list[str]:
    """One row per process. Not splitlines(): ps escapes a newline in a session's arguments
    but not U+2028, and a row cut there can pass for another pid's."""
    return _run(cmd).split("\n")


def _cwds(pids: list[str]) -> dict[str, str]:
    """{pid: cwd} for the pids that still have one."""
    cwds: dict[str, str] = {}
    unread = []
    for pid in pids:
        link = f"/proc/{pid}/cwd"  # Linux: read the cwd symlink; macOS falls to lsof
        if os.path.islink(link):
            with contextlib.suppress(OSError):
                cwds[pid] = os.readlink(link)
        else:
            unread.append(pid)
    if not unread:
        return cwds
    owner = ""
    for ln in _lines([LSOF, "-a", "-d", "cwd", "-p", ",".join(unread), "-Fn"]):
        if ln.startswith("p"):  # lsof heads each process's fields with its pid
            owner = ln[1:]
        elif ln.startswith("n"):
            cwds[owner] = ln[1:]
    return cwds


def _alive(pid: int) -> bool:
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return False
    return True


# options whose value is always there and never holds a space, and options without one
_ONE_WORD_VALUE = frozenset(
    (
        "--model",
        "--fallback-model",
        "--permission-mode",
        "--effort",
        "--session-id",
        "--output-format",
        "--input-format",
    )
)
_NO_VALUE = frozenset(
    "--continue -c --fork-session --dangerously-skip-permissions --verbose".split()
)


def _arguments(command: str) -> Iterator[str]:
    """What follows claude on a command line as ps prints it."""
    words = command.split()
    # a claude that is a script runs as its interpreter's argument: /bin/sh /x/claude --model ...
    program = (n for n, w in enumerate(words) if os.path.basename(w) == "claude")
    return iter(words[next(program, 0) + 1 :])


def _is_headless(command: str) -> bool:
    """Whether claude runs in print mode, as a script or an agent starts it: no session to
    badge, to block a launch or to close. As in _is_remote, the option counts only behind
    options known to end before it, so every doubt ends as a session."""
    rest = _arguments(command)
    for arg in rest:
        name = arg.split("=")[0]
        if name in ("-p", "--print"):
            return True
        if arg in _ONE_WORD_VALUE:
            next(rest, None)
        elif name not in _ONE_WORD_VALUE | _NO_VALUE:
            return False
    return False


def _is_remote(command: str) -> bool:
    """Whether a claude command line, as ps prints it, is a remote-control server: the option
    (--remote-control or --rc) or the subcommand.
    ps joins the arguments with spaces, so a prompt or an option's value that only mentions
    the words looks much the same, and a plain /stop would kill that desk session. The words
    therefore count only behind options known to end before them, and the subcommand only
    with nothing or an option behind it. Every other doubt ends as a desk session, which
    stays. A prompt that starts just like the subcommand ("rc --help says ...") is taken for
    it: ps shows no difference."""
    rest = _arguments(command)
    for arg in rest:
        name = arg.split("=")[0]
        if name in ("--remote-control", "--rc"):
            return True
        if arg in _ONE_WORD_VALUE:
            next(rest, None)
        elif name not in _ONE_WORD_VALUE | _NO_VALUE:
            return arg in ("remote-control", "rc") and bool(
                re.match("$|--?[a-z]", next(rest, ""))
            )
    return False


def _claude_pids() -> list[tuple[int, str, bool | None]]:
    """(pid, cwd, is_rc) of every live claude — is_rc marks a remote-control server, and is
    None when ps would not say. One scan feeds every consumer (the desk badge/takeover take
    the non-RC subset, the external-RC badge/stop the RC subset), so their notion of "a
    claude" can't drift apart: a filter fixed in one place but not another would badge
    sessions the ✕ can't close.
    At most three calls however many sessions; three per pid took 165 ms for eight."""
    me = str(os.getpid())
    pids = []
    for ln in _lines([PS, "-A", "-ww", "-o", "pid=", "-o", "ppid=", "-o", "comm="]):
        match ln.split(None, 2):
            # ppid: our own `claude auth status` probe is not a session
            case [pid, ppid, comm] if ppid != me:
                if os.path.basename(comm.strip()) == "claude":
                    pids.append(pid)
    if not pids:
        return []
    listed = _lines([PS, "-ww", "-o", "pid=", "-o", "command=", "-p", ",".join(pids)])
    rows = [row for ln in listed if len(row := ln.split(None, 1)) == 2]
    is_rc = {pid: _is_remote(command) for pid, command in rows}
    headless = {pid for pid, command in rows if _is_headless(command)}
    pids = [pid for pid in pids if pid not in headless]
    cwds = _cwds(pids)
    return [(int(pid), cwds[pid], is_rc.get(pid)) for pid in pids if pid in cwds]


# The scan behind both badges, cached so the 5s /status poll doesn't fork ps/lsof per viewer
# per tick; .invalidate() makes a just-closed session drop off the next poll. The pids a ✕
# kills never come from here: _sessions() scans afresh.
live_claudes = cfg.ttl_cached(lambda: cfg.DESK_TTL)(_claude_pids)


def _sessions(proj: str, rc: bool) -> list[int]:
    """Live claude pids rooted in proj of the desk (rc=False) or remote-control (rc=True)
    kind. Scoped by cwd, so another project's sessions are never touched; one of unknown
    kind is in neither list, because these are the pids a ✕ signals."""
    root = cfg.project_dir(proj)
    return [
        pid
        for pid, cwd, is_rc in _claude_pids()
        if is_rc is rc and (cwd == root or cwd.startswith(root + os.sep))
    ]


def desktop_sessions(proj: str) -> list[int]:
    """Desk (non-RC) claude in proj — the clients a resuming remote session would collide
    with, and what takeover closes."""
    return _sessions(proj, rc=False)


def remote_sessions(proj: str) -> list[int]:
    """Remote-control claude in proj started outside the launcher (a launcher tmux rc-
    session's project shows as running() instead) — what the external-RC ✕ closes."""
    return _sessions(proj, rc=True)


def _rel_project(rel: str) -> str:
    """The project a cwd belongs to: "group/name" when the first path segment is a
    category (matching projects()' shape), else the first segment."""
    parts = rel.split(os.sep)
    if parts[0] in cfg.GROUPS and len(parts) > 1:
        return f"{parts[0]}/{parts[1]}"
    return parts[0]


def _badged(rc: bool) -> list[str]:
    """Projects with a live desk (rc=False) or remote-control (rc=True) claude rooted in
    them, keyed as projects() shapes names. Current Claude Code auto-pairs interactive desk
    sessions with the phone, and an RC session started in a terminal is phone-drivable too —
    both are invisible to the launcher's tmux dots, which is exactly what these badges add."""
    added = [(rp + os.sep, label) for label, rp in cfg.extra_roots().items()]
    parent = cfg.PARENT + os.sep
    out = set()
    for _, cwd, is_rc in live_claudes():
        # unknown kind shows as desk: hiding it would let a launch start a second session
        if bool(is_rc) is not rc:
            continue
        for pre, label in added:
            if cwd.startswith(pre):
                out.add(f"{label}/{cwd.removeprefix(pre).split(os.sep)[0]}")
                break
        else:
            if cwd.startswith(parent):
                out.add(_rel_project(cwd.removeprefix(parent)))
    return sorted(out)


def desk_projects() -> list[str]:
    return _badged(rc=False)


def rc_projects() -> list[str]:
    return _badged(rc=True)


def _kill_pids(pids: list[int]) -> list[int]:
    """SIGTERM, wait, SIGKILL any straggler — graceful so each claude flushes its transcript
    and deregisters before dying; the thread stays resumable. Returns the pids acted on."""
    for pid in pids:
        with contextlib.suppress(ProcessLookupError):
            os.kill(pid, signal.SIGTERM)
    # monotonic: an NTP/DST step must not shorten the SIGKILL grace
    deadline = time.monotonic() + 5
    while time.monotonic() < deadline and any(_alive(p) for p in pids):
        time.sleep(0.15)
    for pid in pids:
        if _alive(pid):
            with contextlib.suppress(ProcessLookupError):
                os.kill(pid, signal.SIGKILL)
    return pids


def takeover(proj: str) -> list[int]:
    """Close desk claude for proj so a resuming remote session isn't a second client on the
    thread. Returns the pids acted on, for the audit log."""
    return _kill_pids(desktop_sessions(proj))


def close_remote(proj: str) -> list[int]:
    """The external-RC ✕: close remote-control sessions for proj started outside the
    launcher, by killing the process (same graceful SIGTERM/SIGKILL as takeover)."""
    return _kill_pids(remote_sessions(proj))
