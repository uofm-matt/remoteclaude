#!/bin/sh
# The JVM tests, with the app's client talking to a real Go server in the contract suite's
# sealed world. Needs go, python3, tmux, git, openssl and gradle. Arguments go to gradle.
set -e
cd "$(dirname "$0")/.."
server="$(mktemp -d)/rcgo"
go -C go build -o "$server" .
RC_CONTRACT_CMD="$server" python3 -m tests.contract.world \
  gradle -p android testDebugUnitTest --stacktrace "$@"
# without the server the contract tests skip themselves, which must not pass for a run
python3 - <<'EOF'
import xml.etree.ElementTree as ET
from pathlib import Path

results = Path("android/app/build/test-results/testDebugUnitTest")
suite = ET.parse(results / "TEST-com.matt.rclauncher.ServerContractTest.xml").getroot()
ran = int(suite.get("tests", 0)) - int(suite.get("skipped", 0))
print(f"contract tests against the Go server: {ran} ran, {suite.get('skipped')} skipped")
raise SystemExit(ran == 0 or suite.get("skipped") != "0")
EOF
