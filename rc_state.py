"""Shared state vocabulary for the remote-control awareness system.

The session cluster (rc_sessions.py), the status reader (rc_status.py), and the Claude Code
hook (rc_state_hook.py) all import these, so the state names, the rank, the directory, and
the TTL can't drift apart between them. Before this was extracted, a state renamed in the
hook's event map simply fell out of the launcher's rank filter with no error.
"""

import contextlib
import json
import math
import os
import time
from pathlib import Path
from types import MappingProxyType

STATE_DIR = Path(os.environ.get("RC_STATE_DIR", Path.home() / ".cache" / "rc-state"))
STATE_TTL = float(os.environ.get("RC_STATE_TTL", "3600"))

# turn state -> priority; these keys are the entire state vocabulary
RANK = MappingProxyType({"working": 3, "waiting": 2, "idle": 1})

# Claude Code hook event -> turn state (every value is a RANK key, or None for no change)
EVENT_STATE = MappingProxyType(
    {
        "UserPromptSubmit": "working",
        "Notification": "waiting",
        "Stop": "idle",
        # a subagent finishing, or a compact starting a session mid-turn, says nothing about
        # the turn, so the state stays as it was (None); only Stop ends a turn
        "SubagentStop": None,
        "SessionStart": "idle",
    }
)


def _live(d: dict, now: float) -> bool:
    """A known state with a finite timestamp inside STATE_TTL. Anything else a file can hold
    (a list for the state, a string or an enormous number for ts) is not live, never raised."""
    state, ts = d.get("state"), d.get("ts", 0)
    if not (isinstance(state, str) and state in RANK and isinstance(ts, int | float)):
        return False
    try:
        return math.isfinite(ts) and now - ts <= STATE_TTL
    except OverflowError:  # an integer too large for a float
        return False


def forget(state_dir: Path, project: str) -> None:
    """Drop what project's ended sessions left. A session that crashed or was killed never ran
    its SessionEnd hook, and its last state would go on speaking for the project until
    STATE_TTL, over the next session's own."""
    for f in state_dir.glob("*.json"):
        with contextlib.suppress(ValueError, OSError):
            d = json.loads(f.read_text())
            if isinstance(d, dict) and d.get("project") == project:
                f.unlink()


def valid_states(state_dir: Path, now: float | None = None) -> list[dict]:
    """State files in state_dir that parse, are fresh (within STATE_TTL), and carry a known
    state — the single read filter behind the launcher's session_states() and rc_status's
    live(), so the on-disk schema and the staleness rule live in one place, not two. A corrupt,
    wrongly shaped or unreadable file is skipped, never raised (rc_status runs in the zsh RPROMPT). state_dir
    is a parameter because each caller redirects its own STATE_DIR (tests, and the env override
    resolved at import in each module)."""
    now = time.time() if now is None else now
    out = []
    for f in state_dir.glob("*.json"):
        try:
            d = json.loads(f.read_text())
        except (ValueError, OSError):  # not JSON, not UTF-8, or an absurdly long number
            continue
        if isinstance(d, dict) and _live(d, now):
            out.append(d)
    return out
