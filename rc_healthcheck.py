#!/usr/bin/env python3
"""Login-health watchdog for the RC launcher.

`claude remote-control` needs a valid claude.ai OAuth login. If it lapses
(long idle, a `claude logout` to clear relay ghosts, a revoked token), every
project tap dies silently and you can't re-login from the phone — you're
locked out until you're back at the Mac. This runs on a timer (LaunchAgent),
checks `claude auth status`, and notifies on failure so you fix it before you
need it. It also checks free disk space, that the launcher answers, and once a
day how long this computer's `rcgo login` has left. Healthy runs just append a
line to the log and stay quiet.

Set RC_NOTIFY_URL to an ntfy topic (or any webhook) to also get a phone push;
unset, it falls back to a local desktop notification (macOS or Linux) only.
"""

import http.client
import json
import os
import platform
import re
import shutil
import ssl
import subprocess
import urllib.error
import urllib.request
from datetime import datetime
from pathlib import Path

from rc_claude import MT, auth_status

NOTIFY_URL = os.environ.get("RC_NOTIFY_URL", "")
# Read from env, not by importing rc_config — the watchdog stays independent of the launcher
# tree so it still runs when the launcher is broken. Defaults match rc_config's own.
SHARE = os.path.realpath(
    os.path.expanduser(os.environ.get("RC_SHARE_DIR", "~/rc-share"))
)
PORT = int(os.environ.get("RC_LAUNCHER_PORT") or "8787")  # empty must not ValueError
# absolute floor beats a percent: 10% of 1 TB is still 100 GB of false calm
MIN_FREE_GB = 5.0
LIVENESS_TIMEOUT = 5.0
# open() past any HTTP_PROXY: a corporate proxy must not intercept the localhost probe and
# report the launcher down. Named so tests can stub it.
_open = urllib.request.build_opener(urllib.request.ProxyHandler({})).open
CONFIG = os.path.expanduser("~/.config/rc-launcher")
TLS_PORT = int(os.environ.get("RC_TLS_PORT") or "8788")
LOGIN_REMINDERS = {30, 14, 7, 3, 2, 1, 0}  # days left


# title and message travel as argv, so no text is ever parsed as AppleScript
_APPLESCRIPT = (
    "on run {t, m}",
    "display notification m with title t",
    "end run",
)


def notify(title: str, msg: str) -> None:
    if platform.system() == "Darwin":
        script = [part for line in _APPLESCRIPT for part in ("-e", line)]
        sent = subprocess.run(
            ["osascript", *script, title, msg], capture_output=True, text=True
        )
        if sent.returncode:
            print(f"notification failed: {sent.stderr.strip()}", flush=True)
    elif shutil.which("notify-send"):
        subprocess.run(["notify-send", title, msg], capture_output=True)
    if NOTIFY_URL:
        try:
            req = urllib.request.Request(
                NOTIFY_URL, data=msg.encode(), headers={"Title": title}
            )
            urllib.request.urlopen(req, timeout=10)
        except (OSError, ValueError, http.client.HTTPException) as e:
            print(f"phone push failed: {str(e) or type(e).__name__}", flush=True)


def check_disk() -> None:
    """Notify if the boot volume or the share is running out — the failure that silently
    downed the launcher before. Each path is probed independently."""
    for label, path in (("boot volume", "/"), ("rc-share", SHARE)):
        try:
            st = os.statvfs(path)
        except OSError:
            continue
        free_gb = st.f_bavail * st.f_frsize / 1024**3
        if free_gb < MIN_FREE_GB:
            low = f"{label} ({path}) has {free_gb:.1f} GiB free"
            print(f"low disk: {low}", flush=True)
            notify("RC launcher: low disk", low)


def check_launcher() -> str:
    """GET the unauthenticated /version. Notify if the launcher isn't answering (a crash-loop
    or wedge the login check can't see), and return the running build stamp for the log —
    blank when unreachable."""
    try:
        with _open(f"http://127.0.0.1:{PORT}/version", timeout=LIVENESS_TIMEOUT) as r:
            body = json.loads(r.read())
        if isinstance(body, dict) and "version" in body:
            return body["version"]
        # something other than the launcher answered
        problem = "unexpected /version response"
    except (OSError, ValueError, http.client.HTTPException) as e:
        # refused / timeout / HTTPError(OSError) / bad JSON / truncated or malformed HTTP
        problem = str(e) or type(e).__name__
    notify("RC launcher: not responding", f"/version on :{PORT}: {problem}")
    return ""


class _NoRedirect(urllib.request.HTTPRedirectHandler):
    """Our server sends none, and one followed would carry the login token away."""

    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def login_days_left(token: str, now: datetime) -> int:
    """Calendar days until this token ends, -1 when it has. An error means the HTTPS server
    gave no usable answer."""
    if not re.fullmatch(r"rcd_[A-Za-z0-9_-]+", token):
        return -1  # sent as it is, the error would show what the file holds
    trusted = ssl.create_default_context(cafile=os.path.join(CONFIG, "tls", "ca.pem"))
    ask = urllib.request.Request(
        f"https://127.0.0.1:{TLS_PORT}/api/v1/status",
        headers={"Authorization": f"Bearer {token}"},
    )
    opener = urllib.request.build_opener(
        urllib.request.ProxyHandler({}),
        urllib.request.HTTPSHandler(context=trusted),
        _NoRedirect(),
    )
    try:
        with opener.open(ask, timeout=20) as r:
            ends = json.loads(r.read())["token_expires_at"]
    except urllib.error.HTTPError as e:
        if e.code == 401:
            return -1
        raise
    return (datetime.fromisoformat(ends).astimezone(MT).date() - now.date()).days


def check_login(now: datetime) -> None:
    """Remind that `rcgo login` is running out: sessions on this computer start others with its
    token, and only a person at the computer can sign in again."""
    login = Path(CONFIG, "login-token")
    looked = Path(CONFIG, "login-looked-at")  # the day of the last answer: one a day
    today = now.date().isoformat()
    if now.hour < 10 or not login.exists():
        return
    if looked.exists() and looked.read_bytes() == today.encode():
        return
    try:
        left = login_days_left(login.read_text(errors="replace").strip(), now)
    except (OSError, ValueError, KeyError, TypeError, http.client.HTTPException) as e:
        notify("RC launcher: HTTPS server", f"no answer on :{TLS_PORT}: {e!r}")
        return
    if left < 0 or left in LOGIN_REMINDERS:
        when = {-1: "has ended", 0: "ends today", 1: "ends tomorrow"}.get(
            left, f"ends in {left} days"
        )
        notify(
            "RC launcher: sign in again",
            f"The launcher login on this computer {when}. Run `rcgo login` there, or "
            "Claude sessions cannot start others.",
        )
    looked.write_text(today)


def main() -> None:
    # the watchdog can afford a longer probe than the badge
    state, detail = auth_status(timeout=20)
    if state == "unknown":  # one slow start of claude is no login problem
        state, detail = auth_status(timeout=20)
    version = check_launcher()
    print(
        f"{datetime.now(MT):%Y-%m-%d %H:%M:%S} MT  login={state} build={version} "
        f"{detail}".rstrip(),
        flush=True,
    )
    if state != "ok":
        notify(
            "RC launcher: login problem",
            f"claude auth status = {state}. Run `claude /login` on the Mac to "
            "keep Remote Control working.",
        )
    check_disk()
    check_login(datetime.now(MT))


if __name__ == "__main__":
    main()
