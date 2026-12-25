# shellcheck shell=bash
# What the installed service runs with, for install.sh and uninstall.sh to source.

OS="$(uname -s)"

# installed KEY [healthcheck]: the value, or a failure when the service has none. The watchdog's
# plist/unit carries RC_NOTIFY_URL; every other value lives in the launcher's.
installed() {
  local svc=rc-launcher f line
  [ "${2:-}" = healthcheck ] && svc=rc-healthcheck
  case "$OS" in
    Darwin) f="$HOME/Library/LaunchAgents/com.matt.${svc}.plist"  # PlistBuddy prints a notice, not nothing, for a missing file
            [ -f "$f" ] && /usr/libexec/PlistBuddy -c "Print :EnvironmentVariables:$1" "$f" 2>/dev/null ;;
    Linux)  f="$HOME/.config/systemd/user/${svc}.service"
            line="$(grep -m 1 -E "^Environment=\"?$1=" "$f" 2>/dev/null)" || return 1
            case "$line" in
              Environment=\"*) printf '%s\n' "$line" | sed -e "s/^Environment=\"$1=//" -e 's/"$//' -e 's/\\\(.\)/\1/g' -e 's/%%/%/g' ;;
              *) printf '%s\n' "${line#"Environment=$1="}" ;;  # an install before 2026-12-25 quoted nothing
            esac ;;
    *) return 1 ;;
  esac
}
