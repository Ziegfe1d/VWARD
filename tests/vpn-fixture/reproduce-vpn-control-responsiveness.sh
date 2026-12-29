#!/bin/sh
# Usage: reproduce-vpn-control-responsiveness.sh SOURCE_DIR FRESH_OUTPUT_DIR
# Optional GO=/path/to/go AUDIT_RACE=1 AUDIT_COUNT=3. Isolated localhost
# control/TLS fixtures only: TCP substitutes for restricted AF_UNIX, with
# test-only scheduling/capture boundaries. The production tree is untouched.
set -eu
[ "$#" = 2 ] || { echo "Usage: $0 SOURCE_DIR FRESH_OUTPUT_DIR" >&2; exit 2; }
src=$(cd "$1" && pwd)
mkdir "$2"
out=$(cd "$2" && pwd)
here=$(CDPATH= cd -- "$(dirname "$0")" && pwd)
cp "$src"/*.go "$src"/go.mod "$src"/go.sum "$out/"
cp -R "$src/internal" "$src/third_party" "$out/"
cd "$out"
# Refuse to silently test a no-op substitution on a changed source.
one(){ [ "$(grep -Fc "$1" main.go)" = 1 ] || { echo "fixture boundary changed: $1" >&2; exit 3; }; }
one 'net.Listen("unix", socketPath(c))'
one 'r.ok = probe(checkCtx, via, healthURL, true)'
one 'captureDNS(domainCtx, c.LAN, net.ParseIP(c.RouterDNS), domains,'
one 'workerDone = make(chan struct{})'
sed -e 's/net.Listen("unix", socketPath(c))/net.Listen("tcp", os.Getenv("AUDIT_CONTROL_TCP"))/' \
    -e '/r.ok = probe(checkCtx, via, healthURL, true)/a\
                auditDelaySuccessfulNetworkResult(r.ok)' \
    -e 's/captureDNS(domainCtx, c.LAN, net.ParseIP(c.RouterDNS), domains,/auditCaptureDNS(domainCtx, c.LAN, net.ParseIP(c.RouterDNS), domains,/' \
    -e '/workerDone = make(chan struct{})/i\
                auditAutoWorkerStarting(domains)' main.go > main.go.tmp
mv main.go.tmp main.go
for f in vpn_control_latency_external_test vpn_async_network_external_test vpn_crash_status_external_test;do
    cp "$here/$f.go.in" "$f.go"
done
race=
[ "${AUDIT_RACE:-0}" != 1 ] || race=-race
run='^(TestAuditControlLatency|TestAuditCrashStatus|TestAuditStopDuringInitialSubscription|TestAuditVPNGenerationDropsLateSuccess|TestAuditVPNDeathAndCountryWhileProbePending|TestAuditVPNRetrySingleFlight|TestAuditStartupQueueNotConsumedEarly|TestAuditStopJoinsCheckResultPending)$'
timeout=15m
if [ -n "${AUDIT_CONTROL_LOAD_SECONDS:-}" ]; then
    cp "$here/vpn_control_load_external_test.go.in" vpn_control_load_external_test.go
    run='^TestAuditControlLoadSoak$'
    timeout=35m
fi
"${GO:-go}" test $race -buildvcs=false -timeout="$timeout" -count "${AUDIT_COUNT:-1}" -run "$run" -v .
