#!/usr/bin/env bash
# Setup for the Remote Control launcher. Runs on macOS (launchd) or Linux
# (systemd --user). Idempotent: safe to re-run. Does not touch sudo / system
# settings beyond installing tmux — host-specific steps are printed at the end.
set -euo pipefail

unset CDPATH  # with it cd can end up elsewhere, and prints
REPO="$(cd "$(dirname "$0")" && pwd)"
. "$REPO/rc_service.sh"  # OS and installed()
TOKEN_FILE="$HOME/.config/rc-launcher/token"

usage() {
  echo "usage: ./install.sh            install or update the launcher; settings are RC_* variables, see RUNBOOK.md"
  echo "       ./install.sh --reload   restart it, to pick up edited rc_*.py"
  echo "       ./install.sh --https    build the Go server and run it beside the launcher"
}
[ $# -le 1 ] || { usage >&2; exit 2; }
case "${1:-}" in
  ""|--reload|--https) ;;
  -h|--help) usage; exit 0 ;;
  *) usage >&2; exit 2 ;;
esac

# A re-run keeps what the installed service has unless the caller sets the variable, so
# `./install.sh` after `RC_RESUME=fork ./install.sh` does not reset it.
# keep VAR KEY SERVICE DEFAULT: the caller's value when VAR is set (even empty, which clears
# it), else the installed one, else the default
keep() {
  if [ -n "${!1+x}" ]; then printf '%s' "${!1}"; return; fi
  local v; v="$(installed "$2" "${3:-}" || true)"; printf '%s' "${v:-$4}"
}

PORT="$(keep RC_LAUNCHER_PORT RC_LAUNCHER_PORT "" 8787)"
BIND="$(keep RC_LAUNCHER_BIND RC_LAUNCHER_BIND "" 127.0.0.1)"  # 0.0.0.0 puts the web page on the network, in plain HTTP
PROJECTS_PARENT="$(keep RC_PROJECTS_PARENT RC_PROJECTS_PARENT "" "$HOME/projects")"
if [ -n "${RC_REMOTE:-}" ] && [ -n "${RC_SHARE_DIR+x}" ]; then
  unset RC_SHARE_DIR  # the launcher gives it to every session, so here it is nobody's choice
  echo "==> RC_SHARE_DIR of this session is ignored; to change the share, run this outside a session"
fi
SHARE_DIR="$(keep RC_SHARE_DIR RC_SHARE_DIR "" "$HOME/rc-share")"
RESUME="$(keep RC_RESUME RC_RESUME "" continue)"      # continue | fork | off
SPAWN="$(keep RC_SPAWN RC_SPAWN "" same-dir)"         # same-dir | worktree | session
# not GROUPS: that is a read-only bash array of the user's group ids
PROJECT_GROUPS="$(keep RC_PROJECT_GROUPS RC_PROJECT_GROUPS "" "")"  # category dirs to descend one level into
ROOTS="$(keep RC_PROJECT_ROOTS RC_PROJECT_ROOTS "" "")"             # additional project roots, comma/colon-separated
ROOT_PARENTS="$(keep RC_ROOT_PARENTS RC_ROOT_PARENTS "" "")"        # the app may add and remove the folders in these as roots
SNAPSHOT="$(keep RC_SNAPSHOT RC_SNAPSHOT "" "")"                    # 1 = git-checkpoint the tree before each remote turn
# installs before 2026-12-16 wrote bash's GROUPS (one of the user's gids) here; it never meant anything
[ -n "${RC_PROJECT_GROUPS+x}" ] || case " $(id -G) " in *" $PROJECT_GROUPS "*) PROJECT_GROUPS="" ;; esac
CLAUDE_BIN="$(keep RC_CLAUDE_BIN RC_CLAUDE_BIN "" "$HOME/.local/bin/claude")"
TMUX_BIN="$(keep RC_TMUX_BIN RC_TMUX_BIN "" "$(command -v tmux || true)")"
if [ -n "$TMUX_BIN" ] && [ ! -x "$TMUX_BIN" ]; then
  echo "==> no tmux at $TMUX_BIN any more, looking on PATH"
  TMUX_BIN="$(command -v tmux || true)"
fi
PY="$(command -v python3 || true)"
NOTIFY_URL="$(keep RC_NOTIFY_URL RC_NOTIFY_URL healthcheck "")"
# RC_MODEL has no default here: without it the launcher uses its own pin, and an empty one is
# a choice too (no --model at all)
MODEL_SET=1
if [ -n "${RC_MODEL+x}" ]; then MODEL="$RC_MODEL"; else MODEL="$(installed RC_MODEL)" || MODEL_SET=""; fi

load_agent() {  # load_agent LABEL PLIST
  local domain try
  domain="gui/$(id -u)"
  launchctl enable "$domain/$1"  # first: launchd loads no label that is disabled
  launchctl bootout "$domain/$1" 2>/dev/null || true
  # bootout can return before the old process is gone, and bootstrap fails until it is
  for try in 1 2 3 4 5; do
    launchctl bootstrap "$domain" "$2" && return
    [ "$try" = 5 ] || sleep 1
  done
  echo "!! launchd did not load $1, so it is down; run this again"
  return 1
}

# systemd: one word of a unit file in quotes, with what it would expand escaped
q() { printf '"%s"' "$(printf '%s' "$1" | sed -e 's/[\\"]/\\&/g' -e 's/%/%%/g')"; }
exec_start() { q "$1" | sed 's/\$/$$/g'; }  # only there a $ names a variable

# --reload: pick up edited rc_*.py by restarting ONLY the launcher service — no bootout/
# bootstrap, no plist/unit rewrite. Confirm the new code is live via the unauthenticated
# /version (its stamp is a hash of the rc_*.py, so it advances when the source does).
if [ "${1:-}" = "--reload" ]; then
  case "$OS" in
    Darwin) launchctl kickstart -k "gui/$(id -u)/com.matt.rc-launcher" || { echo "!! kickstart failed"; exit 1; } ;;
    Linux)  systemctl --user restart rc-launcher.service || { echo "!! restart failed"; exit 1; } ;;
    *) echo "!! unsupported OS for --reload: $OS"; exit 1 ;;
  esac
  echo "==> reloaded; curl -s localhost:${PORT}/version to confirm the new build stamp"
  exit 0
fi

# --https: build the Go server (go/) and run it as its own service beside the launcher, which
# is not touched. It starts from a copy of the launcher's installed settings, so run this again
# after changing those, and after a change to go/.
if [ "${1:-}" = "--https" ]; then
  case "$OS" in
    Darwin) AGENTS="$HOME/Library/LaunchAgents"; LAUNCHER="$AGENTS/com.matt.rc-launcher.plist" ;;
    Linux)  UNITS="$HOME/.config/systemd/user"; LAUNCHER="$UNITS/rc-launcher.service" ;;
    *) echo "!! unsupported OS for --https: $OS"; exit 1 ;;
  esac
  RCGO="$HOME/.local/bin/rcgo"; TLS="$HOME/.config/rc-launcher/tls"
  [ -f "$LAUNCHER" ] || { echo "!! run ./install.sh first"; exit 1; }
  case "$(installed RC_LAUNCHER_PORT)" in 8788|8789) echo "!! the launcher is on a port this service needs (8788, 8789)"; exit 1 ;; esac
  mkdir -p "$(dirname "$RCGO")"
  go -C "$REPO/go" build -trimpath -o "$RCGO.new" . || { echo "!! go build failed; nothing changed"; exit 1; }
  mv "$RCGO.new" "$RCGO"
  # without a certificate the server runs on plain HTTP only, and with a bad one not at all
  openssl x509 -noout -checkend 0 -in "$TLS/server.pem" >/dev/null 2>&1 || { echo "!! no valid certificate: run '$RCGO cert <lan-ip> <name>.local', then this again"; exit 1; }
  TLS_BIND="$(keep RC_TLS_BIND RC_TLS_BIND https "")"
  case "$TLS_BIND" in *$'\n'*) echo "!! RC_TLS_BIND has to be one line"; exit 1 ;; esac
  if [ "$OS" = Linux ]; then
    # the launcher's own lines but its port, then what differs
    { printf '[Unit]\nDescription=Remote Control launcher, HTTPS server\n[Service]\n'
      printf 'ExecStart=%s\n' "$(exec_start "$RCGO")"
      grep -E '^(WorkingDirectory|Environment)=' "$LAUNCHER" | grep -vE '^Environment="?RC_LAUNCHER_PORT='
      # the server always opens a plain port too, and the launcher has 8787
      printf 'Environment="RC_LAUNCHER_PORT=8789"\nEnvironment="RC_TLS_PORT=8788"\n'
      [ -z "$TLS_BIND" ] || printf 'Environment=%s\n' "$(q "RC_TLS_BIND=$TLS_BIND")"
      printf 'Restart=always\nRestartSec=10\n'
      printf '# a restart must not take the tmux server, and every live RC session, down with it\n'
      printf 'KillMode=process\n[Install]\nWantedBy=default.target\n'
    } > "$UNITS/rc-https.service"
    { systemctl --user daemon-reload && systemctl --user enable rc-https.service \
        && systemctl --user restart rc-https.service; } || { echo "!! systemd did not start rc-https.service"; exit 1; }
    loginctl enable-linger "$(id -un)" 2>/dev/null || echo "    sudo loginctl enable-linger $(id -un)   (or it stops when you log out)"
    echo "==> loaded; curl --cacert $TLS/ca.pem https://127.0.0.1:8788/version to confirm it answers"
    exit 0
  fi
  "$PY" - "$AGENTS" "$RCGO" "$TLS_BIND" <<'EOF'
import plistlib
import sys
from pathlib import Path

agents, rcgo, tls_bind = Path(sys.argv[1]), sys.argv[2], sys.argv[3]
service = plistlib.loads((agents / "com.matt.rc-launcher.plist").read_bytes())
logs = Path(service["StandardOutPath"]).parent
service |= {
    "Label": "com.matt.rc-https",
    "ProgramArguments": [rcgo],
    "StandardOutPath": str(logs / "rc-https.log"),
    "StandardErrorPath": str(logs / "rc-https.err"),
}
# the server always opens a plain port too, and the launcher has 8787
service["EnvironmentVariables"] |= {"RC_LAUNCHER_PORT": "8789", "RC_TLS_PORT": "8788"}
if tls_bind:
    service["EnvironmentVariables"]["RC_TLS_BIND"] = tls_bind
(agents / "com.matt.rc-https.plist").write_bytes(plistlib.dumps(service))
EOF
  load_agent com.matt.rc-https "$AGENTS/com.matt.rc-https.plist" || exit 1
  echo "==> loaded; curl --cacert $TLS/ca.pem https://127.0.0.1:8788/version to confirm it answers"
  exit 0
fi

echo "==> rc-launcher install (repo: $REPO, os: $OS)"

# 1. python3 + tmux (tmux holds each session so it survives the request returning)
[ -x "$PY" ] || { echo "!! python3 not found on PATH"; exit 1; }
"$PY" -c 'import sys; sys.exit(sys.version_info < (3, 12))' || { echo "!! the launcher needs Python 3.12 or newer, and $PY is $("$PY" -V 2>&1)"; exit 1; }
case "$NOTIFY_URL" in ""|http://?*|https://?*) ;; *) echo "!! RC_NOTIFY_URL is $NOTIFY_URL and has to start with http:// or https:// (RC_NOTIFY_URL= ./install.sh turns the push off)"; exit 1 ;; esac
case "$PORT" in ""|*[!0-9]*|??????*) PORT_OK="" ;; *) [ "$PORT" -ge 1 ] && [ "$PORT" -le 65535 ] && PORT_OK=1 || PORT_OK="" ;; esac
[ -n "$PORT_OK" ] || { echo "!! RC_LAUNCHER_PORT has to be a number from 1 to 65535"; exit 1; }
PORT=$((10#$PORT))  # 08789 is 8789 too
case "$BIND" in *:*) echo "!! RC_LAUNCHER_BIND is $BIND, and the launcher listens on IPv4 only"; exit 1 ;; esac
case "$BIND$PROJECTS_PARENT$SHARE_DIR$RESUME$SPAWN$PROJECT_GROUPS$ROOTS$ROOT_PARENTS$SNAPSHOT$CLAUDE_BIN$TMUX_BIN$NOTIFY_URL$MODEL" in
  *$'\n'*) echo "!! every RC_* setting has to be one line"; exit 1 ;;  # the rest would be lines of the unit file
esac
if [ -f "$HOME/Library/LaunchAgents/com.matt.rc-https.plist" ] || [ -f "$HOME/.config/systemd/user/rc-https.service" ]; then
  case "$PORT" in 8788|8789) echo "!! RC_LAUNCHER_PORT is a port of the HTTPS service (8788, 8789)"; exit 1 ;; esac
fi
if [ -z "$TMUX_BIN" ]; then
  echo "==> installing tmux"
  case "$OS" in
    Darwin) brew install tmux ;;
    Linux)  sudo apt-get install -y tmux 2>/dev/null \
              || sudo dnf install -y tmux 2>/dev/null \
              || sudo pacman -S --noconfirm tmux 2>/dev/null \
              || { echo "!! install tmux manually, then re-run"; exit 1; } ;;
  esac
  TMUX_BIN="$(command -v tmux)"
fi

# 2. claude binary present
[ -x "$CLAUDE_BIN" ] || { echo "!! claude not found at $CLAUDE_BIN (set RC_CLAUDE_BIN)"; exit 1; }

# 3. token (generate once, reuse thereafter; never in the repo). Only the 0600 file
#    holds it — the launcher reads it directly, so the service files below stay
#    secret-free and rotation is delete-file + re-run (or write-file + kickstart).
mkdir -p "$(dirname "$TOKEN_FILE")"
if [ ! -s "$TOKEN_FILE" ]; then
  (umask 077; "$PY" -c "import secrets;print(secrets.token_urlsafe(24))" > "$TOKEN_FILE")
fi
chmod 600 "$TOKEN_FILE"  # one written by hand may be readable by others

# 3b. dedicated file-share drop dir — served at /files (browse, download, upload) and, if you enable
#     SMB by hand, mountable as a Windows drive. A dir of its own, never ~/projects.
mkdir -p "$SHARE_DIR"
chmod 700 "$SHARE_DIR"

# 4. register the turn-state hook (guarded by $RC_REMOTE so it only fires for
#    phone-driven sessions) for desk-side awareness of live remote turns.
"$PY" "$REPO/rc_state_hook.py" --install-hook "$REPO" || { echo "!! hook registration failed"; exit 1; }

# 5. service + login-health watchdog, per OS
x() { printf '%s' "$1" | sed -e 's/&/\&amp;/g' -e 's/</\&lt;/g' -e 's/>/\&gt;/g'; }  # XML-escape
install_launchd() {
  local L="com.matt.rc-launcher" H="com.matt.rc-healthcheck"
  local PLIST="$HOME/Library/LaunchAgents/${L}.plist"
  local HC="$HOME/Library/LaunchAgents/${H}.plist"
  # not /tmp: the macOS tmp cleaner unlinks files there, and a running launcher keeps
  # writing to the unlinked inode, so its log is gone while it works
  local LOGS="$HOME/Library/Logs/rc-launcher"
  mkdir -p "$HOME/Library/LaunchAgents" "$LOGS"
  cat > "$PLIST.new" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>Label</key><string>${L}</string>
  <key>ProgramArguments</key><array>
    <string>$(x "$PY")</string><string>$(x "$REPO")/rc_launcher.py</string>
  </array>
  <key>WorkingDirectory</key><string>$(x "$REPO")</string>
  <key>EnvironmentVariables</key><dict>
    <key>HOME</key><string>$(x "$HOME")</string>
    <key>PATH</key><string>$(x "$(dirname "$PY"):$(dirname "$TMUX_BIN")"):/usr/bin:/bin</string>
    <key>RC_PROJECTS_PARENT</key><string>$(x "$PROJECTS_PARENT")</string>
    <key>RC_CLAUDE_BIN</key><string>$(x "$CLAUDE_BIN")</string>
    <key>RC_TMUX_BIN</key><string>$(x "$TMUX_BIN")</string>
    <key>RC_LAUNCHER_PORT</key><string>$(x "$PORT")</string>
    <key>RC_LAUNCHER_BIND</key><string>$(x "$BIND")</string>
    <key>RC_SHARE_DIR</key><string>$(x "$SHARE_DIR")</string>
    <key>RC_RESUME</key><string>$(x "$RESUME")</string>
    <key>RC_SPAWN</key><string>$(x "$SPAWN")</string>
    <key>RC_PROJECT_GROUPS</key><string>$(x "$PROJECT_GROUPS")</string>
    <key>RC_PROJECT_ROOTS</key><string>$(x "$ROOTS")</string>
    <key>RC_ROOT_PARENTS</key><string>$(x "$ROOT_PARENTS")</string>
    <key>RC_SNAPSHOT</key><string>$(x "$SNAPSHOT")</string>
    ${MODEL_SET:+<key>RC_MODEL</key><string>$(x "$MODEL")</string>}
  </dict>
  <key>RunAtLoad</key><true/><key>KeepAlive</key><true/>
  <key>ThrottleInterval</key><integer>10</integer>
  <key>StandardOutPath</key><string>$(x "$LOGS")/rc-launcher.log</string>
  <key>StandardErrorPath</key><string>$(x "$LOGS")/rc-launcher.err</string>
</dict></plist>
EOF
  cat > "$HC.new" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>Label</key><string>${H}</string>
  <key>ProgramArguments</key><array>
    <string>$(x "$PY")</string><string>$(x "$REPO")/rc_healthcheck.py</string>
  </array>
  <key>EnvironmentVariables</key><dict>
    <key>HOME</key><string>$(x "$HOME")</string>
    <key>PATH</key><string>$(x "$(dirname "$PY")"):/usr/bin:/bin</string>
    <key>RC_CLAUDE_BIN</key><string>$(x "$CLAUDE_BIN")</string>
    <key>RC_NOTIFY_URL</key><string>$(x "$NOTIFY_URL")</string>
    <key>RC_LAUNCHER_PORT</key><string>$(x "$PORT")</string>
    <key>RC_SHARE_DIR</key><string>$(x "$SHARE_DIR")</string>
  </dict>
  <key>RunAtLoad</key><true/><key>StartInterval</key><integer>1800</integer>
  <key>StandardOutPath</key><string>$(x "$LOGS")/rc-healthcheck.log</string>
  <key>StandardErrorPath</key><string>$(x "$LOGS")/rc-healthcheck.err</string>
</dict></plist>
EOF
  # a plist that does not parse would leave both agents unloaded after the bootout below
  plutil -lint "$PLIST.new" "$HC.new" >/dev/null || { rm -f "$PLIST.new" "$HC.new"; echo "!! generated plist is invalid; installed files and services untouched"; exit 1; }
  mv "$PLIST.new" "$PLIST"; mv "$HC.new" "$HC"
  load_agent "$L" "$PLIST" || exit 1
  load_agent "$H" "$HC" || exit 1
}

install_systemd() {
  local U="$HOME/.config/systemd/user"
  mkdir -p "$U"
  cat > "$U/rc-launcher.service" <<EOF
[Unit]
Description=Remote Control launcher
[Service]
ExecStart=$(exec_start "$PY") $(exec_start "$REPO/rc_launcher.py")
WorkingDirectory=${REPO//%/%%}
Environment=$(q "RC_PROJECTS_PARENT=$PROJECTS_PARENT")
Environment=$(q "RC_CLAUDE_BIN=$CLAUDE_BIN")
Environment=$(q "RC_TMUX_BIN=$TMUX_BIN")
Environment=$(q "RC_LAUNCHER_PORT=$PORT")
Environment=$(q "RC_LAUNCHER_BIND=$BIND")
Environment=$(q "RC_SHARE_DIR=$SHARE_DIR")
Environment=$(q "RC_RESUME=$RESUME")
Environment=$(q "RC_SPAWN=$SPAWN")
Environment=$(q "RC_PROJECT_GROUPS=$PROJECT_GROUPS")
Environment=$(q "RC_PROJECT_ROOTS=$ROOTS")
Environment=$(q "RC_ROOT_PARENTS=$ROOT_PARENTS")
Environment=$(q "RC_SNAPSHOT=$SNAPSHOT")
${MODEL_SET:+Environment=$(q "RC_MODEL=$MODEL")}
Restart=always
RestartSec=10
# a restart must not take the tmux server, and every live RC session, down with the launcher
KillMode=process
[Install]
WantedBy=default.target
EOF
  cat > "$U/rc-healthcheck.service" <<EOF
[Unit]
Description=RC launcher login-health watchdog
[Service]
Type=oneshot
ExecStart=$(exec_start "$PY") $(exec_start "$REPO/rc_healthcheck.py")
Environment=$(q "RC_CLAUDE_BIN=$CLAUDE_BIN")
Environment=$(q "RC_NOTIFY_URL=$NOTIFY_URL")
Environment=$(q "RC_LAUNCHER_PORT=$PORT")
Environment=$(q "RC_SHARE_DIR=$SHARE_DIR")
EOF
  cat > "$U/rc-healthcheck.timer" <<EOF
[Unit]
Description=Run RC login-health watchdog every 30 min
[Timer]
OnBootSec=2min
OnUnitActiveSec=30min
[Install]
WantedBy=timers.target
EOF
  systemctl --user daemon-reload
  systemctl --user enable rc-launcher.service
  systemctl --user restart rc-launcher.service  # not enable --now, which leaves a running one on the old settings
  systemctl --user enable --now rc-healthcheck.timer
  loginctl enable-linger "$(id -un)" 2>/dev/null && LINGERS=1 || LINGERS=""
}

case "$OS" in
  Darwin) install_launchd ;;
  Linux)  install_systemd ;;
  *) echo "!! unsupported OS: $OS (expected Darwin or Linux)"; exit 1 ;;
esac

# 6. phone URL + host-specific manual steps
case "$OS" in
  Darwin) IP="$(ipconfig getifaddr en0 2>/dev/null || ipconfig getifaddr en1 2>/dev/null || echo '<host-ip>')" ;;
  Linux)  IP="$(hostname -I 2>/dev/null | awk '{print $1}' || true)"; [ -n "$IP" ] || IP="<host-ip>" ;;
esac
echo
case "$BIND" in
  ""|127.*|localhost)
    PAGE="http://localhost:${PORT}"
    echo "==> launcher loaded. Its page is on this computer only; a phone uses the app (RUNBOOK.md):" ;;
  *)
    case "$BIND" in 0.0.0.0) PAGE="http://${IP}:${PORT}" ;; *) PAGE="http://${BIND}:${PORT}" ;; esac
    echo "==> launcher loaded. Bookmark / Add-to-Home-Screen on your phone:" ;;
esac
echo "    ${PAGE}/?token=<token>     (token: cat $TOKEN_FILE)"
echo "    (never echoed here — a printed token lands in terminal scrollback/transcripts;"
echo "     it's stored once as a cookie, then dropped from the URL)"
echo
echo "==> do these by hand (see RUNBOOK.md):"
echo "    one-time:  $CLAUDE_BIN   then /login   (caches the OAuth token RC needs)"
if [ "$OS" = "Darwin" ]; then
  echo "    sudo pmset -a autorestart 1 sleep 0 disksleep 0   (survive power loss, stay awake)"
  echo "    System Settings -> Users & Groups: temporary auto-login (loads keychain at boot)"
  echo "    System Settings -> General -> Sharing -> Remote Login (optional SSH fallback)"
  echo "    Windows drive mount (optional): Sharing -> File Sharing, share ONLY ${SHARE_DIR}"
  echo "      over SMB (guest off; tick your user 'On' in Options), then on Windows by IP:"
  echo "      net use Z: \\\\${IP}\\$(basename "$SHARE_DIR")"
else
  echo "    keep the host awake / auto-starting per your distro"
  [ -n "$LINGERS" ] || echo "    sudo loginctl enable-linger $(id -un)   (or the launcher stops when you log out)"
fi
echo "    file share: sessions drop into ${SHARE_DIR}; browse at ${PAGE}/files"
echo "    resume: a tap reopens the project's last thread (RC_RESUME=${RESUME}; RC_RESUME=off ./install.sh turns it off)"
echo "    reach this computer from the phone: same LAN, or a VPN / tailnet subnet route to ${IP}"
echo "    optional: RC_NOTIFY_URL=https://ntfy.sh/your-topic ./install.sh  (phone push on login lapse)"
echo "    optional: RC_SNAPSHOT=1 ./install.sh  (git-checkpoint the tree before each remote turn)"
