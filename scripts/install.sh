#!/bin/sh
# DualMeter's public macOS/Linux installer. It intentionally uses a per-user
# service and preserves an existing private configuration on upgrades.
set -eu

default_repository='__DUALMETER_GITHUB_REPOSITORY__'
repository="${DUALMETER_RELEASE_REPOSITORY:-$default_repository}"
version="${DUALMETER_VERSION:-latest}"
config_path="${DUALMETER_CONFIG_PATH:-}"

fail() {
  printf '%s\n' "DualMeter installer: $*" >&2
  exit 1
}

if [ "$repository" = "$default_repository" ]; then
  fail "GitHub Releases has not been configured for this source tree. Set DUALMETER_RELEASE_REPOSITORY=OWNER/REPOSITORY after the public repository is created."
fi

case "$repository" in
  */*) ;;
  *) fail "DUALMETER_RELEASE_REPOSITORY must be OWNER/REPOSITORY" ;;
esac

case "$(uname -s)" in
  Darwin) platform='darwin' ;;
  Linux) platform='linux' ;;
  *) fail "unsupported operating system: $(uname -s)" ;;
esac

case "$(uname -m)" in
  x86_64|amd64) architecture='amd64' ;;
  arm64|aarch64) architecture='arm64' ;;
  *) fail "unsupported processor architecture: $(uname -m)" ;;
esac

if ! command -v curl >/dev/null 2>&1; then
  fail "curl is required to download a verified release"
fi
if command -v sha256sum >/dev/null 2>&1; then
	checksum_tool='sha256sum'
elif command -v shasum >/dev/null 2>&1; then
	checksum_tool='shasum'
else
  fail "sha256sum or shasum is required to verify the release"
fi

asset="dualmeter-$platform-$architecture"
if [ "$version" = 'latest' ]; then
  release_url="https://github.com/$repository/releases/latest/download"
else
  case "$version" in
    v*) ;;
    *) version="v$version" ;;
  esac
  release_url="https://github.com/$repository/releases/download/$version"
fi

temporary_dir="$(mktemp -d "${TMPDIR:-/tmp}/dualmeter-install.XXXXXX")"
cleanup() {
  rm -rf "$temporary_dir"
}
trap cleanup EXIT HUP INT TERM

download() {
  curl --fail --location --proto '=https' --tlsv1.2 --silent --show-error \
    --output "$2" "$1"
}

download "$release_url/checksums.txt" "$temporary_dir/checksums.txt" \
  || fail "could not download release checksums"
download "$release_url/$asset" "$temporary_dir/$asset" \
  || fail "could not download $asset"

expected_checksum="$(awk -v file="$asset" '$2 == file || $2 == ("*" file) { print $1; exit }' "$temporary_dir/checksums.txt")"
if ! printf '%s' "$expected_checksum" | grep -Eq '^[0-9A-Fa-f]{64}$'; then
  fail "checksums.txt does not contain a valid SHA-256 for $asset"
fi
if [ "$checksum_tool" = 'sha256sum' ]; then
  actual_checksum="$(sha256sum "$temporary_dir/$asset" | awk '{print $1}')"
else
  actual_checksum="$(shasum -a 256 "$temporary_dir/$asset" | awk '{print $1}')"
fi
if [ "$actual_checksum" != "$expected_checksum" ]; then
  fail "SHA-256 verification failed for $asset"
fi
chmod 700 "$temporary_dir/$asset"

if [ -z "$config_path" ]; then
  case "$platform" in
    darwin) config_path="$HOME/Library/Application Support/dualmeter/config.json" ;;
    linux) config_path="${XDG_CONFIG_HOME:-$HOME/.config}/dualmeter/config.json" ;;
  esac
fi

if [ ! -f "$config_path" ]; then
  "$temporary_dir/$asset" --init --config "$config_path"
else
  printf 'Using existing private configuration at %s\n' "$config_path"
fi

"$temporary_dir/$asset" service install --config "$config_path" --apply
printf '%s\n' "DualMeter is installed. Configure the display with this bridge's LAN URL and the access_token stored in $config_path."
