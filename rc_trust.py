"""Claude's workspace trust flag, set for a project before its first launch."""

import contextlib
import json
import os
import tempfile
import threading
from pathlib import Path

import rc_config as cfg

# one first launch at a time: two read the same file, and the later write lost a flag
_TRUST_LOCK = threading.Lock()


def ensure_trusted(proj: str) -> None:
    with _TRUST_LOCK:
        _trust(cfg.project_dir(proj), proj)


def _trust(key: str, proj: str) -> None:
    """Pre-accept the workspace trust dialog for the project dir. `claude remote-control`
    refuses to start in an untrusted dir, exiting 1 before it registers with the relay — so
    the app never sees the session and the phone tap silently does nothing, and no trust
    dialog is reachable from the phone. Atomic replace, and only when the flag is missing, to
    avoid racing claude's own frequent writes to this file."""
    file = os.path.realpath(cfg.CLAUDE_JSON)  # a linked one stays a link
    try:
        d = json.loads(Path(file).read_text())
        entry = d.setdefault("projects", {}).setdefault(key, {})
        trusted = entry.get("hasTrustDialogAccepted")
    except FileNotFoundError:
        return  # no ~/.claude.json yet — nothing to pre-trust
    except (OSError, ValueError, AttributeError) as e:
        # unreadable, corrupt or another shape: surface it, don't 500 the launch
        cfg.log_event("trust", proj, f"skip: {e}")
        return
    if trusted:
        return
    entry.setdefault("allowedTools", [])
    entry.setdefault("mcpServers", {})
    entry["hasTrustDialogAccepted"] = True
    # disk full / unwritable: log and continue, don't 500 the launch or orphan a temp
    try:
        # a UNIQUE temp in the same dir: two concurrent first-time-trust launches through a
        # shared temp name could tear ~/.claude.json (and 500 the loser on a vanished temp).
        fd, tmp = tempfile.mkstemp(dir=os.path.dirname(file), prefix=".claude.json.rc")
        try:
            with os.fdopen(fd, "w") as f:
                json.dump(d, f, indent=2)
            os.replace(tmp, file)
        finally:
            with contextlib.suppress(FileNotFoundError):  # it is the file by now
                os.unlink(tmp)
    except OSError as e:
        cfg.log_event("trust", proj, f"skip write: {e}")
