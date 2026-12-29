#!/bin/sh
# Usage: reproduce-vpn-crash.sh SOURCE_DIR OUTPUT_DIR
# SOURCE_DIR is original VWARD Go source; OUTPUT_DIR is a new writable dir.
# Use a test-only TCP listener for restricted cloud where AF_UNIX is denied.
set -eu
source_dir=$(cd "$1" && pwd)
out=$2
mkdir -p "$out"
out=$(cd "$out" && pwd)
here=$(CDPATH= cd -- "$(dirname "$0")" && pwd)
cp "$source_dir"/*.go "$source_dir"/go.mod "$source_dir"/go.sum "$out"/
cp -R "$source_dir"/internal "$out"/
cd "$out"
# Exactly one line changes for fixture transport; the run loop is unmodified.
sed 's/net.Listen("unix", socketPath(c))/net.Listen("tcp", os.Getenv("AUDIT_CONTROL_TCP"))/' main.go > main.go.tmp
mv main.go.tmp main.go
cp "$here/vpn_crash_status_external_test.go.in" vpn_crash_status_external_test.go
"${GO:-go}" test -buildvcs=false -timeout 65s -count 3 -run '^TestAuditCrashStatus$' -v
