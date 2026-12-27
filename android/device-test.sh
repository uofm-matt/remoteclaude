#!/bin/sh
# The app on a connected phone or emulator, against a real Go server in the contract suite's
# sealed world. Only for a device whose installed copy of the app may be replaced and removed.
# Needs what contract-test.sh needs, and adb. Arguments go to gradle.
set -e
cd "$(dirname "$0")/.."
if [ -z "$RC_TLS_BASE" ]; then
  server="$(mktemp -d)/rcgo"
  go -C go build -o "$server" .
  RC_CONTRACT_CMD="$server" exec python3 -m tests.contract.world android/device-test.sh "$@"
fi
for port in "${RC_TLS_BASE##*:}" "${RC_GOOGLE##*:}"; do
  adb reverse "tcp:$port" "tcp:$port"  # so the address is the one in the server's certificate
done
RC_CA_PEM="$(cat "$RC_TLS_CA")" exec gradle -p android connectedDebugAndroidTest --stacktrace \
  "-Pandroid.testInstrumentationRunnerArguments.server=$RC_TLS_BASE" \
  "-Pandroid.testInstrumentationRunnerArguments.token=$RC_DEVICE_TOKEN" \
  "-Pandroid.testInstrumentationRunnerArguments.google=$RC_GOOGLE" "$@"
