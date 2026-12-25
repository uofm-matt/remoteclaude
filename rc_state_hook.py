#!/usr/bin/env python3
"""Claude Code hook: record a remote-control session's turn state for local awareness.

Wired (guarded by $RC_REMOTE) into UserPromptSubmit / Notification / Stop /
SubagentStop / SessionStart / SessionEnd in ~/.claude/settings.json. The launcher
tags remote tmux sessions with RC_REMOTE, and the sessions the RC server spawns
inherit it, so this only fires for phone-driven sessions — never a local desk one.

Writes one JSON file per session under RC_STATE_DIR; rc_status.py reads them so a
local shell can tell when a remote turn is live on the shared working tree.
"""

import json
import os
import shlex
import shutil
import sys
import tempfile
import time
from pathlib import Path

from rc_state import EVENT_STATE as STATE, STATE_DIR


def main() -> None:
    payload = json.load(sys.stdin)
    event = payload.get("hook_event_name", "")
    sid = payload.get("session_id") or os.environ.get("RC_REMOTE", "unknown")
    f = STATE_DIR / f"{sid}.json"

    if event == "SessionEnd":
        f.unlink(missing_ok=True)
        return

    # an event the vocabulary lacks must crash, not paint "working"
    state = STATE[event]
    if state is None or (
        event == "SessionStart" and payload.get("source") == "compact"
    ):
        return
    # Notification covers two very different things: a BLOCKED turn (permission
    # request, a question) and the mere "Claude is waiting for your input" idle ping
    # after a turn ends. Under bypassPermissions the idle ping is nearly the only one
    # that fires, so it painted every finished session as amber "waiting". Idle ping
    # -> idle; anything else stays waiting.
    if (
        event == "Notification"
        and "waiting for your input" in payload.get("message", "").lower()
    ):
        state = "idle"

    STATE_DIR.mkdir(parents=True, exist_ok=True)
    f.write_text(
        json.dumps(
            {
                "state": state,
                "project": os.environ.get("RC_PROJECT", ""),
                "cwd": payload.get("cwd") or os.getcwd(),
                "session_id": sid,
                "event": event,
                "ts": time.time(),
            }
        )
    )


HOOK_COMMAND = '[ -n "$RC_REMOTE" ] && python3 {script}; true'
SCRIPT = "rc_state_hook.py"


SETTINGS = os.path.expanduser("~/.claude/settings.json")
EVENTS = (
    "UserPromptSubmit",
    "Notification",
    "Stop",
    "SubagentStop",
    "SessionStart",
    "SessionEnd",
)


def _is_ours(command: str) -> bool:
    """The command hook_command gives, for wherever the repo was when it was added."""
    before, after = HOOK_COMMAND.split("{script}")
    script = command.removeprefix(before).removesuffix(after)
    return command == before + script + after and (
        script.rstrip("'").endswith(f"/{SCRIPT}")
    )


def _write(settings: dict) -> None:
    """All of it or nothing: a full disk must not cost the user's other settings."""
    file = Path(SETTINGS).resolve()  # a link into a dotfiles folder stays one
    file.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp = tempfile.mkstemp(dir=file.parent, prefix=".settings.json.rc")
    try:
        with os.fdopen(fd, "w") as f:
            f.write(json.dumps(settings, indent=2) + "\n")
        if file.exists():
            shutil.copymode(file, tmp)
        os.replace(tmp, file)
    except BaseException:
        os.unlink(tmp)
        raise


def _without_ours(entries: list[dict], keep: str = "") -> list[dict]:
    """entries less our hooks, except the command keep. A user's own hook in the same entry
    stays, and an entry goes only when nothing else was in it."""
    kept = []
    for e in entries:
        hooks = e.get("hooks", [])
        others = [
            h for h in hooks if (c := h.get("command") or "") == keep or not _is_ours(c)
        ]
        if len(others) == len(hooks):
            kept.append(e)
        elif others:
            kept.append(e | {"hooks": others})
    return kept


def install_hook(repo: str) -> str:
    """Register the state hook on every RC event in settings.json, idempotently — the merge
    install.sh used to embed, now here so uninstall's removal matches it by construction.
    One that names another folder is from before the repo moved, and is replaced."""
    cmd = hook_command(repo)
    p = Path(SETTINGS)
    text = p.read_text() if p.exists() else ""
    d = (
        json.loads(text) if text.strip() else {}
    )  # 0-byte/whitespace is empty; bad JSON raises
    hooks = d.setdefault("hooks", {})
    added = False
    for ev in EVENTS:
        entries = hooks[ev] = _without_ours(hooks.get(ev, []), keep=cmd)
        if not any(
            h.get("command") == cmd for e in entries for h in e.get("hooks", [])
        ):
            entries.append({"hooks": [{"type": "command", "command": cmd}]})
            added = True
    _write(d)
    return f"state hook {'registered' if added else 'already present'} in {p}"


def remove_hook() -> str:
    """Remove the state hook from settings.json, leaving any other hooks intact. Raises
    ValueError when the file is not JSON, which is then left as it is."""
    p = Path(SETTINGS)
    if not p.exists():
        return f"no {p}"
    text = p.read_text()
    if not text.strip():
        return f"empty {p}; nothing to remove"
    d = json.loads(text)
    hooks = d.get("hooks", {})
    # only the events install_hook touches: an unrelated one may hold anything
    for ev in EVENTS:
        entries = hooks.get(ev)
        if not isinstance(entries, list):
            continue
        hooks[ev] = _without_ours(entries)
        if not hooks[ev]:
            del hooks[ev]
    _write(d)
    return f"state hook removed from {p}"


def hook_command(repo: str) -> str:
    """The exact settings.json command install.sh registers."""
    return HOOK_COMMAND.format(script=shlex.quote(f"{repo}/{SCRIPT}"))


def cli(argv: list[str]) -> None:
    """--hook-command/--install-hook <repo> and --remove-hook manage the settings.json hook
    (what install.sh/uninstall.sh call); anything else runs the hook itself."""
    match argv:
        case ["--hook-command", repo]:
            print(hook_command(repo))
        case ["--install-hook", repo]:
            print("  ", install_hook(repo))
        case ["--remove-hook"]:
            print("  ", remove_hook())
        case _:
            main()


if __name__ == "__main__":
    cli(sys.argv[1:])
