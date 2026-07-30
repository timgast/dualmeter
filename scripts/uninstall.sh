#!/bin/sh
# Removes only DualMeter's managed macOS/Linux service files. The private
# configuration remains so reinstalling does not require device setup again.
set -eu

config_path="${DUALMETER_CONFIG_PATH:-}"
case "$(uname -s)" in
  Darwin)
    if [ -z "$config_path" ]; then
      config_path="$HOME/Library/Application Support/dualmeter/config.json"
    fi
    ;;
  Linux)
    if [ -z "$config_path" ]; then
      config_path="${XDG_CONFIG_HOME:-$HOME/.config}/dualmeter/config.json"
    fi
    ;;
  *)
    printf '%s\n' "DualMeter uninstaller: unsupported operating system: $(uname -s)" >&2
    exit 1
    ;;
esac

managed_binary="$(dirname "$config_path")/bin/dualmeter-bridge"
if [ ! -x "$managed_binary" ]; then
  printf '%s\n' "DualMeter uninstaller: managed bridge not found at $managed_binary" >&2
  exit 1
fi

"$managed_binary" service uninstall --config "$config_path"
if [ "${DUALMETER_UNINSTALL_CONFIRM:-}" != '1' ]; then
  printf '%s\n' 'No files were removed. Re-run with DUALMETER_UNINSTALL_CONFIRM=1 to apply the uninstall.'
  exit 0
fi

"$managed_binary" service uninstall --config "$config_path" --apply
