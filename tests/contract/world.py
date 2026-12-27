"""A sealed machine for one launcher process, so its HTTP surface can be exercised for real.

The server under test is any program that reads the RC_* environment and serves the
launcher's routes: rc_launcher.py by default, or whatever RC_CONTRACT_CMD names. It gets its
own HOME, token, projects, share and tmux socket, and a stand-in claude, so nothing here can
see or stop a real session: the process scan does list this machine's own claudes, but none
of them runs under this world's projects directory, and a stop only signals pids that do.

    python3 -m tests.contract.world CMD...   runs CMD with RC_BASE and RC_TOKEN set, and for
                                             v1 RC_TLS_BASE, RC_TLS_CA, RC_DEVICE_TOKEN
                                             and RC_GOOGLE, the stand-in for Google
"""

import contextlib
import hashlib
import http.client
import json
import os
import shlex
import shutil
import signal
import socket
import ssl
import subprocess
import sys
import tempfile
import threading
import time
from datetime import UTC, datetime
from pathlib import Path
from typing import Self

from tests.contract.google import FakeGoogle, settings

REPO = Path(__file__).resolve().parents[2]
TOKEN = "contract-token-0123456789"
DEVICE_TOKEN = "rcd_contract-device-token-0123456789abcdef"
OTHER_DEVICE_TOKEN = "rcd_contract-other-device-token-0123456789"
START_TIMEOUT = 10.0

# Answers `auth status` from a file, notes the argv it was launched with, dies when the
# project says so, shows what it says, and like the real one leaves only on a second interrupt.
FAKE_CLAUDE = """#!/bin/sh
case "$1 $2" in "auth status") exec cat "$HOME/auth.json";; esac
printf '%s\\n' "$@" > .claude-argv
[ -e .claude-dies ] && { cat .claude-dies; exit 1; }
[ -e .claude-says ] && cat .claude-says
[ -e .claude-late ] && { sleep 1.5; echo late boom; exit 1; }
n=0
trap 'n=$((n+1)); [ $n -ge 2 ] && exit 0' INT
while :; do sleep 0.1; done
"""

# what claude's own screen looks like under a thread that talks about its dialogs
TALKING_ABOUT_DIALOGS = """\
⏺ The dialog says "Resume from summary" and ends in
  Enter to confirm · Esc to cancel
⏺ That is the text the launcher looks for.
⏺ I left the rest alone.
⏺ Done.
⏺ Anything else?
╭──────────────────────────╮
│ >                        │
╰──────────────────────────╯
  ? for shortcuts
"""


class World(contextlib.ExitStack):
    """One launcher and everything it can see. Use as a context manager."""

    def __init__(self, login: str = '{"loggedIn": true}') -> None:
        """login: what `claude auth status` prints."""
        super().__init__()
        self._login = login

    def __enter__(self) -> Self:
        super().__enter__()
        if threading.current_thread() is threading.main_thread():
            # a runner killed by SIGTERM would otherwise leave the server and tmux behind
            was = signal.signal(signal.SIGTERM, lambda *_: sys.exit(143))
            self.callback(signal.signal, signal.SIGTERM, was)
        try:
            self._build()
            self._serve()
        except BaseException:
            self.close()
            raise
        return self

    def _build(self) -> None:
        # short path: a tmux socket has to fit in sun_path (104 bytes on macOS)
        root = tempfile.mkdtemp(prefix="rcc-", dir="/tmp")
        self.callback(shutil.rmtree, root, ignore_errors=True)
        self.root = Path(os.path.realpath(root))
        self.projects = self.root / "projects"
        self.share = self.root / "share"
        self.states = self.root / "states"
        self.config = self.root / "config"
        self.bin = self.root / "bin"
        self.more = self.root / "more"
        self.tls = self.config / "tls"
        for d in (
            self.projects,
            self.share,
            self.states,
            self.config,
            self.bin,
            self.more,
            self.tls,
        ):
            d.mkdir()
        (self.config / "token").write_text(TOKEN + "\n")
        self.device_file = self.config / "devices.json"
        self.set_devices(DEVICE_TOKEN, OTHER_DEVICE_TOKEN)
        self.set_certificate()
        self.google = self.enter_context(FakeGoogle(self.root))
        (self.root / "auth.json").write_text(self._login)
        claude = self.root / "claude.sh"
        claude.write_text(FAKE_CLAUDE)
        claude.chmod(0o755)
        # what a live session looks like to the process scan: a process named claude
        (self.bin / "claude").symlink_to(shutil.which("bash") or "/bin/bash")
        self.tmux = shutil.which("tmux") or "/opt/homebrew/bin/tmux"
        self.env = {
            "HOME": str(self.root),
            "PATH": os.environ["PATH"],
            "SHELL": "/bin/sh",
            "TERM": "xterm",
            "LC_ALL": "en_US.UTF-8" if sys.platform == "darwin" else "C.UTF-8",
            "TMUX_TMPDIR": str(self.root),
            "RC_CLAUDE_BIN": str(claude),
            "RC_TMUX_BIN": self.tmux,
            "RC_TLS_BIND": "127.0.0.1",  # the plain port is on this computer only by itself
            "RC_LAUNCHER_TOKEN_FILE": str(self.config / "token"),
            "RC_DEVICE_TOKENS_FILE": str(self.device_file),
            "RC_TLS_DIR": str(self.tls),
            "RC_GOOGLE_KEYS_URL": self.google.url,
            "RC_LAUNCHER_ROOTS_FILE": str(self.config / "roots.json"),
            "RC_LAUNCHER_SETTINGS_FILE": str(self.config / "settings.json"),
            "RC_PROJECTS_PARENT": str(self.projects),
            "RC_PROJECT_GROUPS": "grp",
            "RC_ROOT_PARENTS": str(self.more),
            "RC_SHARE_DIR": str(self.share),
            "RC_STATE_DIR": str(self.states),
            "RC_STOP_WAIT": "2",
            "RC_GIT_TTL": "0",
            "RC_DESK_TTL": "0",
        }

    def set_devices(self, *tokens: str) -> None:
        """Make exactly these device tokens valid, as the server's own file keeps them."""
        devices = [
            {
                "id": f"dev{n}",
                "name": f"contract {n}",
                "sha256": hashlib.sha256(token.encode()).hexdigest(),
                "created": datetime.now(UTC).strftime("%Y-%m-%dT%H:%M:%SZ"),
            }
            for n, token in enumerate(tokens)
        ]
        tmp = self.device_file.with_suffix(".tmp")
        tmp.write_text(json.dumps({"devices": devices}))
        tmp.chmod(0o600)
        tmp.replace(self.device_file)

    def set_certificate(self) -> None:
        """Give the server a new certificate, which is the only one connect_tls trusts.
        server.pem holds the certificate and its key, as `rcgo cert` writes it."""
        cert, key = self.root / "cert.pem", self.root / "key.pem"
        subprocess.run(
            ["openssl", "req", "-x509", "-nodes", "-newkey", "ec"]
            + ["-pkeyopt", "ec_paramgen_curve:secp384r1", "-days", "2"]
            # macOS's LibreSSL otherwise spells the curve out, which Go cannot read
            + ["-pkeyopt", "ec_param_enc:named_curve"]
            + ["-subj", "/CN=contract", "-addext", "subjectAltName=IP:127.0.0.1"]
            + ["-keyout", str(key), "-out", str(cert)],
            check=True,
            capture_output=True,
        )
        tmp = self.tls / "server.tmp"
        tmp.write_text(cert.read_text() + key.read_text())
        tmp.replace(self.tls / "server.pem")
        self.trust = ssl.create_default_context(cafile=cert)

    def _serve(self) -> None:
        with (
            socket.create_server(("127.0.0.1", 0)) as s,
            socket.create_server(("127.0.0.1", 0)) as t,
        ):
            self.port = s.getsockname()[1]
            self.tls_port = t.getsockname()[1]
        cmd = shlex.split(os.environ.get("RC_CONTRACT_CMD", "")) or [
            sys.executable,
            str(REPO / "rc_launcher.py"),
        ]
        self.log = self.root / "server.log"
        with self.log.open("wb") as log:
            self.server = subprocess.Popen(
                cmd,
                env=self.env
                | {
                    "RC_LAUNCHER_PORT": str(self.port),
                    "RC_TLS_PORT": str(self.tls_port),
                },
                cwd=self.root,
                stdout=log,
                stderr=subprocess.STDOUT,
            )
        self.callback(self._stop_server)
        deadline = time.monotonic() + START_TIMEOUT
        while self.server.poll() is None and time.monotonic() < deadline:
            with contextlib.suppress(OSError):
                socket.create_connection(("127.0.0.1", self.port), 1).close()
                return
            time.sleep(0.05)
        raise RuntimeError(f"{cmd} did not start:\n{self.log.read_text()}")

    def _stop_server(self) -> None:
        self.server.terminate()
        try:
            self.server.wait(10)
        except subprocess.TimeoutExpired:
            self.server.kill()
            self.server.wait()
        finally:
            subprocess.run(
                [self.tmux, "kill-server"], env=self.env, capture_output=True
            )

    @property
    def base(self) -> str:
        return f"http://127.0.0.1:{self.port}"

    def connect(self, timeout: float = 30) -> http.client.HTTPConnection:
        return http.client.HTTPConnection("127.0.0.1", self.port, timeout=timeout)

    def connect_tls(self, timeout: float = 30) -> http.client.HTTPSConnection:
        """Verifies the server's certificate, address included."""
        return http.client.HTTPSConnection(
            "127.0.0.1", self.tls_port, timeout=timeout, context=self.trust
        )

    def project(self, name: str, git: bool = False) -> Path:
        path = self.projects / name
        path.mkdir(parents=True, exist_ok=True)
        if git:
            subprocess.run(
                ["git", "init", "-q", "-b", "main", path], env=self.env, check=True
            )
        return path

    def session(
        self, proj: str, remote: bool = False, prompt: str = ""
    ) -> subprocess.Popen:
        """A claude started outside the launcher: at the desk, with a prompt or not, or with
        --remote-control. It blocks on its stdin, so closing the world ends it."""
        argv = [str(self.bin / "claude"), "-c", "read _"]
        if remote:  # what ps shows of it reads as claude -c --remote-control PROJ
            argv[-1] = f" --remote-control {proj} 2>/dev/null || read _"
        if prompt:  # bash runs the file its first argument names
            argv[1:] = prompt.split()
            (self.projects / proj / argv[1]).write_text("read _\n")
        child = subprocess.Popen(argv, cwd=self.projects / proj, stdin=subprocess.PIPE)
        self.enter_context(child)
        # collected as it dies: a zombie still answers the server's "is it gone yet"
        threading.Thread(target=child.wait, daemon=True).start()
        return child


def main() -> int:
    with World() as w:
        w.project("alpha", git=True)
        w.project("beta")
        w.project("grp/gamma")
        (w.share / "hello.txt").write_text("hello\n")
        (w.share / "sub").mkdir()
        (w.more / "extra" / "delta").mkdir(parents=True)
        (w.config / "google.json").write_text(settings())
        env = os.environ | {
            "RC_BASE": w.base,
            "RC_TOKEN": TOKEN,
            "RC_ROOT": str(w.root),
            "RC_TLS_BASE": f"https://127.0.0.1:{w.tls_port}",
            "RC_TLS_CA": str(w.root / "cert.pem"),
            "RC_DEVICE_TOKEN": DEVICE_TOKEN,
            "RC_GOOGLE": w.google.base,
        }
        code = subprocess.run(sys.argv[1:], env=env).returncode
        sys.stderr.write("--- server log\n" + w.log.read_text())
    return code


if __name__ == "__main__":
    raise SystemExit(main())
