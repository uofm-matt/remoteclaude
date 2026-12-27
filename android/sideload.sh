#!/usr/bin/env bash
# Pull the latest CI-built APK and (re)install it on the connected phone.
#
# CI builds are signed with the stable keystore (KEYSTORE_* secrets), so `adb install -r`
# updates in place and app data (the pasted token, cookies, icon) survives; it only
# falls back to uninstall+reinstall on a signature mismatch (e.g. a local unsigned build).
#
#   ./sideload.sh                 # install main's newest build now (waits if it's still building)
#   ./sideload.sh --build         # trigger a fresh build of main first, then install
#   ./sideload.sh --watch         # loop: auto-install each new green build as it lands (Ctrl-C to stop)
#   ./sideload.sh --watch 15      # ...polling every 15s (default 30)
#   ./sideload.sh --local app.apk # skip CI, install a local APK
#   ./sideload.sh --no-launch     # don't start the app after installing
set -euo pipefail

PKG="com.matt.rclauncher"
ACT="$PKG/.MainActivity"
REPO="uofm-matt/remoteclaude"
WF="android.yml"
ART="remote-control-apk"

usage() { echo "usage: $0 [--watch [seconds]] [--build] [--local <apk>] [--no-launch]"; exit 2; }

watch=0; interval=30; build=0; launch=1; local_apk=""
while [ $# -gt 0 ]; do
  case "$1" in
    --watch) watch=1; case "${2:-}" in ''|--*) : ;; *) interval="$2"; shift ;; esac ;;
    --build) build=1 ;;
    --local) local_apk="${2:-}"; shift ;;
    --no-launch) launch=0 ;;
    -h|--help) usage ;;
    *) usage ;;
  esac
  shift
done

command -v adb >/dev/null 2>&1 || { echo "missing: adb"; exit 1; }
adb get-state >/dev/null 2>&1 || { echo "no adb device — plug in the phone with USB debugging on"; exit 1; }

out=""
try_install() {  # adb install, and whether it worked: some versions end with 0 whatever happened
  local rc=0
  out="$(adb install "$@" 2>&1)" || rc=$?
  echo "$out" | tail -1
  [ "$rc" = 0 ] && ! grep -q '^Failure' <<< "$out"
}

install_apk() {
  local apk="$1"
  [ -f "$apk" ] || { echo "no APK at $apk"; return 1; }
  echo ">> install in place: $(basename "$apk")"
  # Stable signing means this updates in place and keeps the home-screen icon + data.
  # Only a signing-key change (e.g. the first switch to the stable key) forces a
  # uninstall+reinstall, after which the icon needs re-adding once.
  if ! try_install -r -d "$apk"; then
    # a failed install leaves the old build on the phone: say so and do not start it as if new
    if grep -q 'INSTALL_FAILED_VERSION' <<< "$out"; then  # Android goes back only for a debug build
      echo "!! the phone has a newer build. To go back, run: adb uninstall $PKG (it has to be paired again then)"; return 1; fi
    grep -qi 'INSTALL_FAILED_UPDATE_INCOMPATIBLE\|signatures do not match' <<< "$out" \
      || { echo "!! install failed — the phone still has the previous build"; return 1; }
    echo ">> signing changed — uninstall + reinstall (re-add the home icon once)"
    adb uninstall "$PKG" >/dev/null 2>&1 \
      || { echo "!! uninstall failed — the phone still has the previous build"; return 1; }
    try_install "$apk" || { echo "!! install failed — the previous build is gone too, so run this again"; return 1; }
  fi
  # CI stamps versionName with the commit, so this line says which build is now installed
  echo ">> installed $(adb shell dumpsys package "$PKG" 2>/dev/null | tr -d '\r' | awk '/versionName=/ { print $1; exit }' || true)"
  [ "$launch" = 1 ] && adb shell am start -n "$ACT" >/dev/null 2>&1 || true
}

if [ -n "$local_apk" ]; then
  install_apk "$local_apk"
  exit 0
fi

command -v gh >/dev/null 2>&1 || { echo "missing: gh"; exit 1; }

fetch_and_install() {
  local rid="$1" tmp failed=0
  tmp="$(mktemp -d)" || return 1
  # checked by hand: a caller that tests this function switches set -e off inside it
  { gh run download "$rid" -R "$REPO" -n "$ART" -D "$tmp" >/dev/null \
    && install_apk "$(find "$tmp" -name '*.apk')"; } || failed=1
  rm -rf "$tmp"
  return "$failed"
}

# only main: the newest build of all may be a branch nobody has reviewed. A pull request from a
# fork's own main counts as branch main too, so those are left out.
newest() {  # newest [gh run list options]
  gh run list -R "$REPO" --workflow="$WF" --branch main --limit 20 "$@" --json databaseId,event \
    --jq '[.[] | select(.event != "pull_request")][0].databaseId // empty'
}

if [ "$build" = 1 ]; then
  echo ">> dispatching a fresh build of main"
  before="$(newest)"
  gh workflow run "$WF" -R "$REPO" --ref main
  for _ in $(seq 20); do  # GitHub lists the run some seconds later
    sleep 3
    RID="$(newest)" || RID=""  # offline for a moment
    [ "${RID:-0}" -le "${before:-0}" ] || break  # the list can lag behind and end with an older one
  done
  [ "${RID:-0}" -gt "${before:-0}" ] || { echo "the new build did not show up on GitHub"; exit 1; }
else
  RID="$(newest)"
fi
[ -n "$RID" ] || { echo "no runs found for $WF"; exit 1; }
echo ">> waiting on run $RID"
last=$((RID - 1))  # what is on the phone: only this run or a later one goes there
if ! gh run watch "$RID" -R "$REPO" --exit-status >/dev/null; then echo "build failed — not installing"
elif fetch_and_install "$RID"; then last="$RID"; fi

if [ "$watch" = 1 ]; then
  echo ">> watching for new successful builds every ${interval}s (Ctrl-C to stop)"
  while true; do
    sleep "$interval"
    rid="$(newest --status success)" || continue  # offline for a moment
    if [ "${rid:-0}" -gt "$last" ]; then  # not only another one: the list can lag behind
      echo ">> new build $rid"
      fetch_and_install "$rid" && last="$rid"
    fi
  done
fi
[ "$last" = "$RID" ] || exit 1
echo ">> done."
