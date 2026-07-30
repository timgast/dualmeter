#!/usr/bin/env bash
set -euo pipefail

root_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
version="${1:-}"

if [[ -z "$version" ]]; then
  echo "usage: scripts/build-release.sh <version>" >&2
  exit 2
fi

release_dir="$root_dir/dist/release/$version"
mkdir -p "$release_dir"

build_target() {
  local goos="$1"
  local goarch="$2"
  local extension=""
  if [[ "$goos" == "windows" ]]; then
    extension=".exe"
  fi
  local output="$release_dir/dualmeter-$goos-$goarch$extension"
  echo "building $output"
  CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
    go build -trimpath -ldflags='-s -w' -o "$output" ./cmd/dualmeter
}

cd "$root_dir"
for target in \
  "darwin amd64" \
  "darwin arm64" \
  "linux amd64" \
  "linux arm64" \
  "windows amd64" \
  "windows arm64"; do
  build_target $target
done

(
  cd "$release_dir"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum dualmeter-* > checksums.txt
  else
    shasum -a 256 dualmeter-* > checksums.txt
  fi
)

echo "release assets written to $release_dir"
