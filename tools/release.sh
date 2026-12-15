#!/usr/bin/env bash
# SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
# Builds every OffPing download into dist/ (not in git): the offping binary for Linux (PC and Raspberry Pi) and
# macOS, the signed Android app, and SHA256SUMS. It publishes nothing; attaching dist/ to a GitHub release is a
# separate, deliberate step (owner's OK).
#   tools/release.sh 0.4.0
set -euo pipefail
version="${1:?usage: tools/release.sh <version>}"
repo="$(cd "$(dirname "$0")/.." && pwd)"
dist="$repo/dist/offping-$version"
rm -rf "$dist" && mkdir -p "$dist"

cd "$repo/go"
go vet ./... && go test ./... > /dev/null
for target in linux/amd64 linux/arm64 darwin/arm64 darwin/amd64; do
  os="${target%/*}"; arch="${target#*/}"
  out="$dist/offping-$version-$os-$arch"
  GOOS=$os GOARCH=$arch CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=$version" -o "$out" ./cmd/offping
  echo "built $(basename "$out")"
done

cd "$repo/android"
export JAVA_HOME="${JAVA_HOME:-/opt/homebrew/opt/openjdk@17}"
./gradlew -q test assembleRelease
apk="app/build/outputs/apk/release/app-release.apk"
if ! "$ANDROID_SDK_BUILD_TOOLS/apksigner" verify "$apk" 2>/dev/null; then
  echo "the APK is not signed: create the release key first (android/README.md)" >&2
  exit 1
fi
cp "$apk" "$dist/offping-gateway-$version.apk"
echo "built offping-gateway-$version.apk"

cd "$dist"
shasum -a 256 offping-* > SHA256SUMS
cat SHA256SUMS
