#!/bin/sh
# Usage: reproduce-vpn-control-load.sh SOURCE_DIR FRESH_OUTPUT_DIR SECONDS
# Optional GO=/path/to/go AUDIT_RACE=1. Nothing runs without explicit duration.
set -eu
[ "$#" = 3 ] || { echo "Usage: $0 SOURCE_DIR FRESH_OUTPUT_DIR SECONDS" >&2; exit 2; }
case "$3" in ''|*[!0-9]*) echo 'Duration must be integral seconds (15–1800)' >&2; exit 2;; esac
[ "$3" -ge 15 ] && [ "$3" -le 1800 ] || { echo 'Duration outside 15–1800 seconds' >&2; exit 2; }
[ "${AUDIT_COUNT:-1}" = 1 ] || { echo 'Optional load runner accepts one repetition per invocation' >&2; exit 2; }
here=$(CDPATH= cd -- "$(dirname "$0")" && pwd)
AUDIT_CONTROL_LOAD_SECONDS=$3 exec "$here/reproduce-vpn-control-responsiveness.sh" "$1" "$2"
