"""How a folder's path and a project's name are written. Depends on nothing else here."""

import contextlib
import fcntl
import os
import re
import sys

NAME_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9_-]*\Z")  # must start alphanumeric: no dot
# (rc-<name>.pane is an untargetable tmux session), no leading _ or - (meta/scratch dirs like
# _archive shouldn't list as projects; a leading - is a shell/tmux arg-injection shape)


def real_dir(path: str) -> str:
    """realpath, in the case the disk has. macOS takes a folder typed in any case and realpath
    keeps it as typed, while lsof reports the disk's own: a session in it matched nothing, so
    a launch started a second one beside it."""
    path = os.path.realpath(os.path.expanduser(path))
    if sys.platform == "darwin":  # pragma: no cover - coverage is measured on Linux
        with contextlib.suppress(OSError):
            fd = os.open(path, os.O_RDONLY | os.O_DIRECTORY)  # else a pipe blocks
            try:
                found = fcntl.fcntl(fd, fcntl.F_GETPATH, bytes(1024))
            finally:
                os.close(fd)
            return os.fsdecode(found.rstrip(b"\0"))
    return path
