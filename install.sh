#!/usr/bin/env bash
# Setup for the Remote Control launcher. Runs on macOS (launchd) or Linux
# (systemd --user). Idempotent: safe to re-run. Does not touch sudo / system
# settings beyond installing tmux — host-specific steps are printed at the end.
set -euo pipefail

REPO="$(cd "$(dirname "$0")" && pwd)"
OS="$(uname -s)"
TOKEN_FILE="$HOME/.config/rc-launcher/token"

# What the installed service already has: a re-run keeps those values unless the caller sets
# the variable, so `./install.sh` after `RC_RESUME=fork ./install.sh` does not reset it.
# The watchdog's plist/unit carries RC_NOTIFY_URL; every other value lives in the launcher's.
installed() {  # installed KEY [healthcheck]  -> the value, or nothing
  local svc=rc-launcher f
  [ "${2:-}" = healthcheck ] && svc=rc-healthcheck
  case "$OS" in
    Darwin) f="$HOME/Library/LaunchAgents/com.matt.${svc}.plist"  # PlistBuddy prints a notice, not nothing, for a missing file
            [ -f "$f" ] && /usr/libexec/PlistBuddy -c "Print :EnvironmentVariables:$1" "$f" 2>/dev/null || true ;;
    Linux)  sed -n "s/^Environment=$1=//p" "$HOME/.config/systemd/user/${svc}.service" 2>/dev/null | head -n 1 ;;
  esac
}
# keep VAR KEY SERVICE DEFAULT: the caller's value when VAR is set (even empty, which clears
# it), else the installed one, else the default
keep() {
  if [ -n "${!1+x}" ]; then printf '%s' "${!1}"; return; fi
  local v; v="$(installed "$2" "${3:-}")"; printf '%s' "${v:-$4}"
}

PORT="$(keep RC_LAUNCHER_PORT RC_LAUNCHER_PORT "" 8787)"
PROJECTS_PARENT="$(keep RC_PROJECTS_PARENT RC_PROJECTS_PARENT "" "$HOME/projects")"
SHARE_DIR="$(keep RC_SHARE_DIR RC_SHARE_DIR "" "$HOME/rc-share")"
RESUME="$(keep RC_RESUME RC_RESUME "" continue)"      # continue | fork | off
TAKEOVER="$(keep RC_TAKEOVER RC_TAKEOVER "" 1)"       # 1 = close the project's desktop session first
SPAWN="$(keep RC_SPAWN RC_SPAWN "" same-dir)"         # same-dir | worktree | session
# not GROUPS: that is a read-only bash array of the user's group ids
PROJECT_GROUPS="$(keep RC_PROJECT_GROUPS RC_PROJECT_GROUPS "" "")"  # category dirs to descend one level into
ROOTS="$(keep RC_PROJECT_ROOTS RC_PROJECT_ROOTS "" "")"             # additional project roots, comma/colon-separated
SNAPSHOT="$(keep RC_SNAPSHOT RC_SNAPSHOT "" "")"                    # 1 = git-checkpoint the tree before each remote turn
# installs before 2026-12-16 wrote bash's GROUPS (a numeric gid) here; it never meant anything
[ -n "${RC_PROJECT_GROUPS+x}" ] || case "$PROJECT_GROUPS" in *[!0-9]*) ;; *) PROJECT_GROUPS="" ;; esac
CLAUDE_BIN="$(keep RC_CLAUDE_BIN RC_CLAUDE_BIN "" "$HOME/.local/bin/claude")"
TMUX_BIN="$(keep RC_TMUX_BIN RC_TMUX_BIN "" "$(command -v tmux || true)")"
PY="$(command -v python3 || true)"
NOTIFY_URL="$(keep RC_NOTIFY_URL RC_NOTIFY_URL healthcheck "")"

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
  # shortcut: launchd only, add a systemd unit when a Linux host needs it
  [ "$OS" = Darwin ] || { echo "!! --https is macOS only so far"; exit 1; }
  AGENTS="$HOME/Library/LaunchAgents"; RCGO="$HOME/.local/bin/rcgo"; TLS="$HOME/.config/rc-launcher/tls"
  [ -f "$AGENTS/com.matt.rc-launcher.plist" ] || { echo "!! run ./install.sh first"; exit 1; }
  case "$(installed RC_LAUNCHER_PORT)" in 8788|8789) echo "!! the launcher is on a port this service needs (8788, 8789)"; exit 1 ;; esac
  mkdir -p "$(dirname "$RCGO")"
  go -C "$REPO/go" build -trimpath -o "$RCGO.new" . || { echo "!! go build failed; nothing changed"; exit 1; }
  mv "$RCGO.new" "$RCGO"
  # without a certificate the server runs on plain HTTP only, and with a bad one not at all
  openssl x509 -noout -checkend 0 -in "$TLS/server.pem" >/dev/null 2>&1 || { echo "!! no valid certificate: run '$RCGO cert <lan-ip> <name>.local', then this again"; exit 1; }
  "$PY" - "$AGENTS" "$RCGO" <<'EOF'
import plistlib
import sys
from pathlib import Path

agents, rcgo = Path(sys.argv[1]), sys.argv[2]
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
(agents / "com.matt.rc-https.plist").write_bytes(plistlib.dumps(service))
EOF
  launchctl enable "gui/$(id -u)/com.matt.rc-https"  # first: launchd loads no label that is disabled
  launchctl bootout "gui/$(id -u)/com.matt.rc-https" 2>/dev/null || true
  # bootout can return before the old process is gone, and bootstrap fails until it is
  for try in 1 2 3 4 5; do
    launchctl bootstrap "gui/$(id -u)" "$AGENTS/com.matt.rc-https.plist" && break
    [ "$try" = 5 ] && { echo "!! launchd did not load it, so HTTPS is down; run this again"; exit 1; }
    sleep 1
  done
  echo "==> loaded; curl --cacert $TLS/ca.pem https://127.0.0.1:8788/version to confirm it answers"
  exit 0
fi

echo "==> rc-launcher install (repo: $REPO, os: $OS)"

# 1. python3 + tmux (tmux holds each session so it survives the request returning)
[ -x "$PY" ] || { echo "!! python3 not found on PATH"; exit 1; }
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
  "$PY" -c "import secrets;print(secrets.token_urlsafe(24))" > "$TOKEN_FILE"
  chmod 600 "$TOKEN_FILE"
fi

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
    <key>RC_SHARE_DIR</key><string>$(x "$SHARE_DIR")</string>
    <key>RC_RESUME</key><string>$(x "$RESUME")</string>
    <key>RC_TAKEOVER</key><string>$(x "$TAKEOVER")</string>
    <key>RC_SPAWN</key><string>$(x "$SPAWN")</string>
    <key>RC_PROJECT_GROUPS</key><string>$(x "$PROJECT_GROUPS")</string>
    <key>RC_PROJECT_ROOTS</key><string>$(x "$ROOTS")</string>
    <key>RC_SNAPSHOT</key><string>$(x "$SNAPSHOT")</string>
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
  for x in "$L:$PLIST" "$H:$HC"; do
    launchctl bootout "gui/$(id -u)/${x%%:*}" 2>/dev/null || true
    launchctl bootstrap "gui/$(id -u)" "${x#*:}"
    launchctl enable "gui/$(id -u)/${x%%:*}"
  done
}

install_systemd() {
  local U="$HOME/.config/systemd/user"
  mkdir -p "$U"
  cat > "$U/rc-launcher.service" <<EOF
[Unit]
Description=Remote Control launcher
[Service]
ExecStart=${PY} ${REPO}/rc_launcher.py
WorkingDirectory=${REPO}
Environment=RC_PROJECTS_PARENT=${PROJECTS_PARENT}
Environment=RC_CLAUDE_BIN=${CLAUDE_BIN}
Environment=RC_TMUX_BIN=${TMUX_BIN}
Environment=RC_LAUNCHER_PORT=${PORT}
Environment=RC_SHARE_DIR=${SHARE_DIR}
Environment=RC_RESUME=${RESUME}
Environment=RC_TAKEOVER=${TAKEOVER}
Environment=RC_SPAWN=${SPAWN}
Environment=RC_PROJECT_GROUPS=${PROJECT_GROUPS}
Environment=RC_PROJECT_ROOTS=${ROOTS}
Environment=RC_SNAPSHOT=${SNAPSHOT}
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
ExecStart=${PY} ${REPO}/rc_healthcheck.py
Environment=RC_CLAUDE_BIN=${CLAUDE_BIN}
Environment=RC_NOTIFY_URL=${NOTIFY_URL}
Environment=RC_LAUNCHER_PORT=${PORT}
Environment=RC_SHARE_DIR=${SHARE_DIR}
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
  systemctl --user enable --now rc-launcher.service
  systemctl --user enable --now rc-healthcheck.timer
  command -v loginctl >/dev/null && loginctl enable-linger "$USER" 2>/dev/null || true
}

case "$OS" in
  Darwin) install_launchd ;;
  Linux)  install_systemd ;;
  *) echo "!! unsupported OS: $OS (expected Darwin or Linux)"; exit 1 ;;
esac

# 6. phone URL + host-specific manual steps
case "$OS" in
  Darwin) IP="$(ipconfig getifaddr en0 2>/dev/null || ipconfig getifaddr en1 2>/dev/null || echo '<host-ip>')" ;;
  Linux)  IP="$(hostname -I 2>/dev/null | awk '{print $1}')"; [ -n "$IP" ] || IP="<host-ip>" ;;
esac
echo
echo "==> launcher loaded. Bookmark / Add-to-Home-Screen on your phone:"
echo "    http://${IP}:${PORT}/?token=<token>     (token: cat $TOKEN_FILE)"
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
  echo "    keep the host awake / auto-starting per your distro (lingering is already enabled)"
fi
echo "    file share: sessions drop into ${SHARE_DIR}; browse at http://${IP}:${PORT}/files"
echo "    resume: taps reopen the project's last thread and close its desktop session first"
echo "      (RC_RESUME=${RESUME}, RC_TAKEOVER=${TAKEOVER}); disable with RC_RESUME=off / RC_TAKEOVER=0 ./install.sh"
echo "    reach it: same LAN, or a VPN / tailnet subnet route to ${IP}"
echo "    optional: RC_NOTIFY_URL=https://ntfy.sh/your-topic ./install.sh  (phone push on login lapse)"
echo "    optional: RC_SNAPSHOT=1 ./install.sh  (git-checkpoint the tree before each remote turn)"
