#!/usr/bin/env bash
set -euo pipefail
release=false
if [[ ${1:-} == --release ]]; then
  release=true
  shift
fi
if [[ $# != 2 ]]; then
  echo "Usage: $0 [--release] recording.json new-directory" >&2
  exit 2
fi
# Resolve the caller's paths before switching to the module root.
input=$1
output=$2
[[ $input == /* ]] || input="$PWD/$input"
[[ $output == /* ]] || output="$PWD/$output"
cd "$(dirname "$0")/.."
go run ./examples/playground -export "$input" -out "$output" -release="$release"
echo "Static replay exported to $output"
