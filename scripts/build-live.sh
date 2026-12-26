#!/usr/bin/env bash
# Prepare an image build context without sending a checkout or toolchain to the host.
set -euo pipefail
cd "$(dirname "$0")/.."
out=${1:?usage: scripts/build-live.sh NEW_DIRECTORY}
mkdir "$out"
CGO_ENABLED=0 GOOS=linux GOARCH="${LIVE_ARCH:-amd64}" go build -trimpath -ldflags='-s -w' -o "$out/playground" ./examples/playground

# With -trimpath runtime.Caller resolves to RPCinGo/examples/playground/...
# Keep only the files used by the read-only snippet API.
awk -F'"' '/: *\{"[^"]+\.go",/ {print $4}' examples/playground/source.go | sort -u |
while IFS= read -r file; do
  mkdir -p "$out/RPCinGo/$(dirname "$file")"
  cp "$file" "$out/RPCinGo/$file"
done
test -s "$out/RPCinGo/pkg/loadbalancer/consistent.go"
cp examples/playground/Containerfile "$out/"
