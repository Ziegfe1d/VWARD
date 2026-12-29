#!/bin/sh
# Known limitation audit for 1.0.15; test-only local CONNECT/TLS endpoints.
# Usage: reproduce-vpn-status-transfer-limitation.sh SOURCE_DIR FRESH_OUTPUT_DIR
set -eu
[ "$#" = 2 ] || { echo "Usage: $0 SOURCE_DIR FRESH_OUTPUT_DIR" >&2; exit 2; }
src=$(cd "$1" && pwd)
mkdir "$2"
out=$(cd "$2" && pwd)
here=$(CDPATH= cd -- "$(dirname "$0")" && pwd)
cp "$src"/*.go "$src/go.mod" "$src/go.sum" "$out/"
cp -R "$src/internal" "$src/third_party" "$out/"
cp "$here/vpn_transfer_audit_test.go.in" "$out/vpn_transfer_audit_test.go"
cd "$out"
race=
[ "${AUDIT_RACE:-0}" != 1 ] || race=-race
"${GO:-go}" test $race -buildvcs=false -timeout=3m -count "${AUDIT_COUNT:-1}" -run '^TestAuditStatusProbeFalseHealthy16KiB$' -v .
