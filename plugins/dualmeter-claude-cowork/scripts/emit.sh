#!/bin/sh
# The Cowork plugin passes only fixed, semantic state values. This script never
# reads hook stdin, so prompts, tool arguments, and tool output stay private.
set -eu

state=${1:-}
detail=${2:-}
ttl=${3:-}

case "$state" in
  thinking|working|attention|completed|error) ;;
  *) exit 0 ;;
esac

case "$detail" in
  prompt|tool|approval|done|turn) ;;
  *) exit 0 ;;
esac

case "$ttl" in
  ''|*[!0-9]*) exit 0 ;;
esac

user_home=${HOME:-}
[ -n "$user_home" ] || exit 0

if [ "$(uname -s)" = "Darwin" ]; then
  dualmeter_dir="$user_home/Library/Application Support/dualmeter"
else
  dualmeter_dir="${XDG_CONFIG_HOME:-$user_home/.config}/dualmeter"
fi

helper="$dualmeter_dir/hooks/dualmeter-hook"
config="$dualmeter_dir/config.json"
[ -x "$helper" ] && [ -r "$config" ] || exit 0

exec "$helper" hook emit \
  --quiet \
  --source dualmeter \
  --config "$config" \
  --provider claude \
  --state "$state" \
  --detail "$detail" \
  --ttl "$ttl"
