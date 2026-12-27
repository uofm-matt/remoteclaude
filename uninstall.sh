#!/usr/bin/env bash
# Remove the state hook from settings.json, unload the launcher + watchdog, and stop any live
# RC sessions. Keeps the saved token. Works on macOS or Linux. Exits 1 when something is left.
set -euo pipefail

unset CDPATH  # with it cd can end up elsewhere, and prints
REPO="$(cd "$(dirname "$0")" && pwd)"
. "$REPO/rc_service.sh"  # OS and installed()
TMUX_BIN="${RC_TMUX_BIN:-$(installed RC_TMUX_BIN || true)}"  # read before its file goes
[ -x "$TMUX_BIN" ] || TMUX_BIN="$(command -v tmux || true)"

left=0
problem() { echo "!! $1"; left=1; }
delete() { rm -f "$1" || problem "could not delete $1"; }

# first, because stopping the sessions can end this script when it runs in one of them
python3 "$REPO/rc_state_hook.py" --remove-hook \
  || problem "the state hook is still in ~/.claude/settings.json: delete the entries that name rc_state_hook.py"

unloaded() {  # bootout can return before launchd has let go
  local _
  for _ in 1 2 3 4 5; do
    launchctl print "$1" >/dev/null 2>&1 || return 0
    sleep 1
  done
  return 1
}
case "$OS" in
  Darwin)
    for l in com.matt.rc-launcher com.matt.rc-healthcheck com.matt.rc-https; do
      launchctl bootout "gui/$(id -u)/${l}" 2>/dev/null || true
      unloaded "gui/$(id -u)/${l}" || problem "launchd still has ${l}"
      delete "$HOME/Library/LaunchAgents/${l}.plist"
    done
    ;;
  Linux)
    U="$HOME/.config/systemd/user"
    for name in rc-launcher.service rc-https.service rc-healthcheck.timer; do
      [ -f "$U/$name" ] || continue
      # one that did not stop keeps its file, which is how the next run knows of it
      if systemctl --user disable --now "$name"; then delete "$U/$name"
      else problem "systemd did not stop ${name}"; fi
    done
    [ -f "$U/rc-healthcheck.timer" ] || delete "$U/rc-healthcheck.service"
    systemctl --user daemon-reload || problem "systemd did not reload its units"
    ;;
esac

if [ -n "$TMUX_BIN" ]; then
  # the launcher's server, not the one of a session this may run in
  t() { env -u TMUX -u TMUX_TMPDIR "$TMUX_BIN" "$@"; }
  # only names the launcher gives (NAME_RE in rc_paths.py), which hold nothing the shell splits
  if ! listed="$(t list-sessions -F '#{session_name}' 2>&1)"; then
    case "$listed" in
      *"no server running"*|*"No such file or directory"*) ;;
      *) problem "tmux did not list its sessions: $listed" ;;
    esac
    listed=""
  fi
  sessions="$(grep -xE 'rc-[A-Za-z0-9][A-Za-z0-9_+-]*' <<< "$listed" || true)"
  # the one this runs in goes last, because ending it ends this script
  mine=""
  [ -z "${TMUX:-}" ] || mine="$("$TMUX_BIN" display-message -p '#{session_name}' 2>/dev/null || true)"
  for s in $(grep -vxF -- "$mine" <<< "$sessions" || true) $(grep -xF -- "$mine" <<< "$sessions" || true); do
    t kill-session -t "=$s" 2>/dev/null \
      || ! t has-session -t "=$s" 2>/dev/null \
      || problem "tmux did not close $s"
  done
else
  problem "there is no tmux to ask for the launcher's sessions, so any that still run were left"
fi

[ "$left" = 1 ] || echo "rc-launcher unloaded; its sessions stopped."
echo "(kept in ~/.config/rc-launcher: the token, the device tokens, this computer's login-token, google.json, and in tls/ the private CA and its key."
echo " Delete them to rotate. The Go server's binary stays at ~/.local/bin/rcgo.)"
exit "$left"
