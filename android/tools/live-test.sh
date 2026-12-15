#!/usr/bin/env bash
# SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
# Runs the app's network code (ServerClient) against a real Go `offping` in companion mode on this computer.
# Uses a temporary folder, 127.0.0.1 only, a fake allowed number and the local Ollama model; never the real gateway.
#   android/tools/live-test.sh            (OLLAMA_MODEL picks the model; the Mac uses qwen3.8-4b-distill:latest)
set -euo pipefail
repo="$(cd "$(dirname "$0")/../.." && pwd)"
tmp="$(mktemp -d)"
trap 'kill "${server:-0}" 2>/dev/null || true; rm -rf "$tmp"' EXIT
(cd "$repo/go" && go build -o "$tmp/offping" ./cmd/offping)
cat > "$tmp/.env" <<ENV
export GATEWAY_MODE=companion
export PHONE_LISTEN=127.0.0.1:18443
export ALLOWED_NUMBERS=+919999999999
export OLLAMA_MODEL=${OLLAMA_MODEL:-qwen3:4b-instruct}
export POLL_SECONDS=1
ENV
chmod 600 "$tmp/.env"
unset GATEWAY_URL GATEWAY_FALLBACK_URL NTFY_TOPIC SMS_PIN
line="$("$tmp/offping" pair | grep -o 'offping://[^ ]*')"
"$tmp/offping" run > "$tmp/server.log" 2>&1 &
server=$!
for _ in $(seq 50); do nc -z 127.0.0.1 18443 2>/dev/null && break; sleep 0.1; done
cd "$repo/android"
export JAVA_HOME="${JAVA_HOME:-/opt/homebrew/opt/openjdk@17}"
status=0
OFFPING_TEST_LINE="$line" ./gradlew test --rerun-tasks -i > "$tmp/gradle.log" 2>&1 || status=$?
grep -E "live reply:|FAILED|tests completed|BUILD" "$tmp/gradle.log" || true
grep -ho 'testsuite name="[^"]*" tests="[0-9]*" skipped="[0-9]*" failures="[0-9]*" errors="[0-9]*"' \
  app/build/test-results/testDebugUnitTest/*.xml || true
echo "--- server log"
sed -E 's/\+91[0-9]{6}/+91XXXXXX/g' "$tmp/server.log"
exit $status
