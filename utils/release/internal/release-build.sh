#!/usr/bin/env bash
# Builds agls for every platform it's released on, as <out-dir>/agls_<os>_<arch>.tar.gz plus
# checksums.txt (SHA-256), each archive holding agls, LICENSE and NOTICE. Runs in release.yml, or on a developer machine to try a build.
# utils/release/external/install.sh downloads by these names.
#
# Usage: utils/release/internal/release-build.sh <version> <out-dir>
set -euo pipefail

if (($# != 2)); then
  echo "usage: utils/release/internal/release-build.sh <version> <out-dir>" >&2
  exit 2
fi
version=$1
mkdir -p "$2"
out=$(cd "$2" && pwd)
cd "$(dirname "$0")/../../.."

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

archives=()
for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64; do
  echo "== $target"
  CGO_ENABLED=0 GOOS=${target%/*} GOARCH=${target#*/} go build -trimpath \
    -ldflags "-s -w -X main.version=$version" -o "$work/agls" .
  archive=agls_${target/\//_}.tar.gz
  cp LICENSE NOTICE "$work/"
  tar -czf "$out/$archive" -C "$work" agls LICENSE NOTICE
  archives+=("$archive")
done

cd "$out"
if command -v sha256sum >/dev/null; then sha256sum "${archives[@]}"; else shasum -a 256 "${archives[@]}"; fi >checksums.txt
cat checksums.txt
