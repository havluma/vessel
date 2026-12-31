#!/bin/sh
# Wake Wick: one round (look, say, remember). Usage: sh boot.sh [folder]
# The folder defaults to the one this script is in. Needs `vessel` on PATH and a model login.
# Run it from cron or a systemd timer to wake Wick now and then, e.g. every hour.
set -eu
dir="${1:-$(cd "$(dirname "$0")" && pwd)}"
command -v vessel >/dev/null 2>&1 || { echo "boot: vessel is not installed or not on PATH (see SEED.md)" >&2; exit 1; }
[ -f "$dir/vessel.toml" ] || { echo "boot: no vessel.toml in $dir" >&2; exit 1; }
exec vessel run "$dir" </dev/null   # never waits for input; ends within its time limit
