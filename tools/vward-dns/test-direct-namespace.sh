#!/bin/sh
# Privileged disposable CI only; never execute on the live router.
set -eu
[ "$(id -u)" = 0 ] || { echo 'direct namespace test needs root and disposable CI privileges' >&2; exit 1; }
for c in ip ping unshare nsenter go timeout; do command -v "$c" >/dev/null || { echo "missing CI dependency: $c" >&2; exit 1; }; done
cd "$(dirname "$0")"
work=$(mktemp -d /tmp/vward-direct-lab.XXXXXX)
trap 'rm -rf "$work"' EXIT
go test -c -tags vward_direct_namespace -o "$work/direct.test" .
parent=$(readlink /proc/self/ns/net)
VWARD_DIRECT_NS_TEST=1 VWARD_DIRECT_PARENT_NS="$parent" timeout -k 5s 75s unshare --net "$work/direct.test" -test.run '^TestDirectTwoInterfaceNamespace$' -test.v -test.timeout=60s
