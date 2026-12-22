#!/bin/sh
set -u

ROOT="$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)"
SOURCE="$ROOT/components/wan-guard/scripts/vward-wan-guard.sh"
WORK="$(mktemp -d "${TMPDIR:-/tmp}/vward-wan-recovery.XXXXXX")"
trap 'rm -rf "$WORK"' EXIT
trap 'exit 1' HUP INT TERM

fail(){ echo "FAIL: $*" >&2; exit 1; }

grep -Fq 'WAN_BOUNCE_MARKER="$REC_DIR/owned-down"' "$SOURCE" ||
    fail "WAN bounce has no durable in-process recovery marker"
grep -Fq 'trap wan_signal_exit 1 2 15' "$SOURCE" ||
    fail "WAN Guard signals do not use compensating recovery"

printf '. "%s"\n' "$ROOT/components/runtime/lib/vward-runtime-admission.sh" > "$WORK/functions.sh"
sed -n \
    -e '/^wg_recovery_dir()/,/^}/p' \
    -e '/^wg_num()/,/^}/p' \
    -e '/^wg_reset_fail()/,/^}/p' \
    -e '/^wg_reset_all()/,/^}/p' \
    -e '/^wg_bucket_count()/,/^}/p' \
    -e '/^wg_bucket_inc()/,/^}/p' \
    -e '/^wan_run_up()/,/^}/p' \
    -e '/^wan_restore_incomplete_bounce()/,/^}/p' \
    -e '/^wan_signal_exit()/,/^}/p' \
    -e '/^wan_recover()/,/^}/p' \
    "$SOURCE" >> "$WORK/functions.sh"
cat > "$WORK/admin-fixture.sh" <<'SH'
vward_valid_ndm_name() { case "$1" in ''|*[!A-Za-z0-9._-]*) return 1;; esac; }
vward_tool() { command -v "$1"; }
vward_rci_get() {
    [ "$1" = "show/interface?name=${WAN_TEST_PROFILE_IFACE:-ISP}" ] || return 1
    state=$(cat "$WAN_TEST_ADMIN_FILE" 2>/dev/null || echo running)
    case "${WAN_TEST_INTERFACE_STATE:-}" in down) state=disabled ;; unknown) state=unknown ;; esac
    printf '{"id":"ProviderFixture","name":"%s","summary":{"layer":{"conf":"%s"}}}\n' "${WAN_TEST_PROFILE_IFACE:-ISP}" "$state"
}
SH
printf '. "%s"\n' "$WORK/admin-fixture.sh" >> "$WORK/functions.sh"

# Test the production probe branch with the healthy route and each fallback
# trigger. Keep the two alternate probes available on unconfirmed rounds.
sed -n '/^wg_probe_paths()/,/^}/p' "$SOURCE" > "$WORK/probes.sh"
cat >> "$WORK/probes.sh" <<'SH'
test_ping() {
    for destination do :; done
    printf '%s\n' "$destination" >> "$WG_PROBE_LOG"
    [ "$destination" != 1.0.0.1 ] || [ "$WG_PROBE_PRIMARY" = 0 ]
}
PING=test_ping ETH=eth-sample GW=192.0.2.1
INTERNET=$1 DNS_ACCESSIBLE=$2 WG_PROBE_PRIMARY=$3
wg_probe_paths
printf '%s %s %s\n' "$PING_CF" "$PING_GW" "$PING_YA"
SH
WG_PROBE_LOG="$WORK/wg-probes.log"; export WG_PROBE_LOG
for sample in 'true true 0|0 skipped skipped|1' 'true true 1|1 0 0|3' \
    'false true 0|0 0 0|3' 'true false 0|0 0 0|3'; do
    IFS='|' read -r scenario result count <<CASE
$sample
CASE
    : > "$WG_PROBE_LOG"
    test "$(sh "$WORK/probes.sh" $scenario)" = "$result" &&
        test "$(wc -l < "$WG_PROBE_LOG")" -eq "$count" ||
        fail "unexpected WAN probes for $scenario"
done

for fn in wan_run_up wan_restore_incomplete_bounce wan_signal_exit wan_recover; do
    grep -q "^$fn()" "$WORK/functions.sh" || fail "missing $fn helper"
done

cat > "$WORK/ndmc" <<'SH'
#!/bin/sh
printf '%s\n' "$*" >> "$WAN_TEST_LOG"
if [ "${*% down}" != "$*" ]; then
    if [ "${WAN_TEST_SIGNAL_DOWN:-0}" = 1 ]; then
        kill -TERM "$WAN_TEST_PARENT_PID"
    fi
    [ "${WAN_TEST_FAIL_DOWN:-0}" != 1 ] || { echo "error: rejected"; exit 1; }
    printf '%s\n' disabled > "$WAN_TEST_ADMIN_FILE"
elif [ "${*% up}" != "$*" ]; then
    [ "${WAN_TEST_FAIL_UP:-0}" != 1 ] || exit 1
    printf '%s\n' running > "$WAN_TEST_ADMIN_FILE"
fi
exit 0
SH
chmod +x "$WORK/ndmc"

WAN_TEST_LOG="$WORK/ndmc.log"
WAN_TEST_ADMIN_FILE="$WORK/admin-state"
export WAN_TEST_LOG WAN_TEST_ADMIN_FILE
VWARD_AGENTS_CONF="$WORK/agents.conf"
VWARD_COMPONENT_STATE="$WORK/components"
export VWARD_AGENTS_CONF VWARD_COMPONENT_STATE
printf '%s\n' 'network=act' > "$VWARD_AGENTS_CONF"
NDMC="$WORK/ndmc"
VWARD_WAN_INTERFACE=ISP
REC_DIR="$WORK/state"
WAN_BOUNCE_MARKER="$REC_DIR/owned-down"
REC_LOG="$WORK/recovery.log"
WAN_BOUNCE_PHASE=IDLE
WAN_CANCEL_REQUESTED=0
LOCKDIR="$WORK/lock"
mkdir -p "$REC_DIR"

# Avoid retry delays in the isolated failure simulation.
sleep(){ :; }

. "$WORK/functions.sh"
vward_lock_take "$LOCKDIR" || fail "could not take WAN lock"
LOCK_OWNED=1

printf '%s\nid=%s\n' ISP ProviderFixture > "$WAN_BOUNCE_MARKER"
printf '%s\n' disabled > "$WAN_TEST_ADMIN_FILE"
wan_restore_incomplete_bounce || fail "startup recovery rejected a successful WAN up"
[ ! -e "$WAN_BOUNCE_MARKER" ] || fail "successful recovery retained owned-down marker"
grep -Fq 'interface ISP up' "$WAN_TEST_LOG" || fail "startup recovery did not request WAN up"

: > "$WAN_TEST_LOG"
printf '%s\nid=%s\n' ISP ProviderFixture > "$WAN_BOUNCE_MARKER"
printf '%s\n' disabled > "$WAN_TEST_ADMIN_FILE"
if (wan_signal_exit); then
    fail "signal handler returned success"
fi
[ ! -e "$WAN_BOUNCE_MARKER" ] || fail "signal recovery retained owned-down marker"
grep -Fq 'interface ISP up' "$WAN_TEST_LOG" || fail "signal recovery did not request WAN up"

# The in-memory phase alone cannot authorize recovery.
: > "$WAN_TEST_LOG"
WAN_BOUNCE_PHASE=OWNED_DOWN
rm -f "$WAN_BOUNCE_MARKER"
if (wan_signal_exit); then
    fail "owned-down signal handler returned success"
fi
[ ! -s "$WAN_TEST_LOG" ] || fail "a missing marker authorized WAN up"
WAN_BOUNCE_PHASE=IDLE

# Cancellation while waiting for the lock does not compensate another job.
: > "$WAN_TEST_LOG"
printf '%s\nid=%s\n' ISP ProviderFixture > "$WAN_BOUNCE_MARKER"
printf '%s\n' disabled > "$WAN_TEST_ADMIN_FILE"
if (LOCK_OWNED=0; wan_signal_exit); then
    fail "an unowned signal handler returned success"
fi
[ -f "$WAN_BOUNCE_MARKER" ] && [ ! -s "$WAN_TEST_LOG" ] || fail "unowned cancellation touched WAN"

: > "$WAN_TEST_LOG"
printf '%s\nid=%s\n' ISP ProviderFixture > "$WAN_BOUNCE_MARKER"
printf '%s\n' disabled > "$WAN_TEST_ADMIN_FILE"
WAN_TEST_FAIL_UP=1
export WAN_TEST_FAIL_UP
if wan_restore_incomplete_bounce; then
    fail "failed WAN up was reported as recovered"
fi
[ -f "$WAN_BOUNCE_MARKER" ] || fail "failed recovery lost its retry marker"

printf '%s\n' OLD_INTERFACE > "$WAN_BOUNCE_MARKER"
wan_restore_incomplete_bounce || fail "foreign marker was not quarantined"
[ ! -e "$WAN_BOUNCE_MARKER" ] || fail "foreign marker still blocks recovery"
[ -f "$WAN_BOUNCE_MARKER.invalid.$$" ] || fail "foreign marker was not quarantined"

unset WAN_TEST_FAIL_UP
rm -f "$WAN_BOUNCE_MARKER"
printf '%s\n' running > "$WAN_TEST_ADMIN_FILE"

# Exercise the real bounce path: a rejected down must never authorize an up.
: > "$WAN_TEST_LOG"
WAN_TEST_FAIL_DOWN=1
export WAN_TEST_FAIL_DOWN
CONFIRM_FAILURES=1
BOUNCE_COOLDOWN=0
MAX_BOUNCE_HOUR=10
MAX_BOUNCE_DAY=10
DETAIL=test
WAN_BOUNCE_PHASE=IDLE
WAN_CANCEL_REQUESTED=0
wan_recover PHY_DOWN
[ "$ACTION" = WAN_BOUNCE_DOWN_UNVERIFIED ] || fail "failed down has wrong action: $ACTION"
grep -Fq 'interface ISP down' "$WAN_TEST_LOG" || fail "failed-down scenario did not attempt down"
if grep -Fq 'interface ISP up' "$WAN_TEST_LOG"; then
    fail "failed down incorrectly forced WAN up"
fi
[ ! -e "$WAN_BOUNCE_MARKER" ] || fail "failed down created ownership marker"

# A normal accepted bounce must down, up, and clear ownership.
: > "$WAN_TEST_LOG"
unset WAN_TEST_FAIL_DOWN
rm -rf "$REC_DIR"
mkdir -p "$REC_DIR"
DETAIL=test
WAN_BOUNCE_PHASE=IDLE
WAN_CANCEL_REQUESTED=0
wan_recover PHY_DOWN
grep -Fq 'interface ISP down' "$WAN_TEST_LOG" || fail "normal bounce missed down"
grep -Fq 'interface ISP up' "$WAN_TEST_LOG" || fail "normal bounce missed up"
[ ! -e "$WAN_BOUNCE_MARKER" ] || fail "normal bounce retained ownership marker"

# An interface already disabled must not become VWARD's recovery obligation.
: > "$WAN_TEST_LOG"
WAN_TEST_INTERFACE_STATE=down
wan_recover PHY_DOWN
[ "$ACTION" = WAN_BOUNCE_STATE_UNVERIFIED ] || fail "pre-existing shutdown was not reported"
[ ! -s "$WAN_TEST_LOG" ] && [ ! -e "$WAN_BOUNCE_MARKER" ] || fail "pre-existing shutdown was changed"
unset WAN_TEST_INTERFACE_STATE

# Run a separate shell so TERM during the five-second bounce wait cannot kill
# this test process.  The signal handler must compensate with up and exit.
cat > "$WORK/term-scenario.sh" <<'SH'
#!/bin/sh
set -u
. "$1"
NDMC="$2"; WAN_TEST_LOG="$3"; export WAN_TEST_LOG
VWARD_WAN_INTERFACE=ISP; REC_DIR="$4"; WAN_BOUNCE_MARKER="$REC_DIR/owned-down"
REC_LOG="$5"; CONFIRM_FAILURES=1; BOUNCE_COOLDOWN=0
MAX_BOUNCE_HOUR=10; MAX_BOUNCE_DAY=10; DETAIL=test
WAN_BOUNCE_PHASE=IDLE; WAN_CANCEL_REQUESTED=0
mkdir -p "$REC_DIR"
LOCKDIR="$REC_DIR/lock"
vward_lock_take "$LOCKDIR" || exit 98
LOCK_OWNED=1
sleep(){ [ "$1" = 5 ] && kill -TERM "$$" || :; }
trap wan_signal_exit 1 2 15
wan_recover PHY_DOWN
exit 99
SH
chmod +x "$WORK/term-scenario.sh"
: > "$WAN_TEST_LOG"
if sh "$WORK/term-scenario.sh" "$WORK/functions.sh" "$NDMC" "$WAN_TEST_LOG" \
    "$WORK/term-state" "$REC_LOG"; then
    fail "TERM during bounce returned success"
fi
grep -Fq 'interface ISP down' "$WAN_TEST_LOG" || fail "TERM scenario missed down"
grep -Fq 'interface ISP up' "$WAN_TEST_LOG" || fail "TERM scenario did not restore up"
[ ! -e "$WORK/term-state/owned-down" ] || fail "TERM recovery retained marker"

# TERM delivered while ndmc down is running must be deferred until its return
# code establishes whether VWARD owns a compensating up.
cat > "$WORK/down-signal-scenario.sh" <<'SH'
#!/bin/sh
set -u
. "$1"
NDMC="$2"; WAN_TEST_LOG="$3"; export WAN_TEST_LOG
VWARD_WAN_INTERFACE=ISP; REC_DIR="$4"; WAN_BOUNCE_MARKER="$REC_DIR/owned-down"
REC_LOG="$5"; CONFIRM_FAILURES=1; BOUNCE_COOLDOWN=0
MAX_BOUNCE_HOUR=10; MAX_BOUNCE_DAY=10; DETAIL=test
WAN_BOUNCE_PHASE=IDLE; WAN_CANCEL_REQUESTED=0
WAN_TEST_SIGNAL_DOWN=1; WAN_TEST_PARENT_PID=$$
WAN_TEST_FAIL_DOWN="$6"
export WAN_TEST_SIGNAL_DOWN WAN_TEST_PARENT_PID WAN_TEST_FAIL_DOWN
mkdir -p "$REC_DIR"
LOCKDIR="$REC_DIR/lock"
vward_lock_take "$LOCKDIR" || exit 98
LOCK_OWNED=1
sleep(){ :; }
trap wan_signal_exit 1 2 15
wan_recover PHY_DOWN
exit 99
SH
chmod +x "$WORK/down-signal-scenario.sh"

: > "$WAN_TEST_LOG"
if sh "$WORK/down-signal-scenario.sh" "$WORK/functions.sh" "$NDMC" "$WAN_TEST_LOG" \
    "$WORK/down-signal-ok" "$REC_LOG" 0; then
    fail "deferred TERM after accepted down returned success"
fi
grep -Fq 'interface ISP up' "$WAN_TEST_LOG" || fail "accepted down was not compensated after TERM"

: > "$WAN_TEST_LOG"
if sh "$WORK/down-signal-scenario.sh" "$WORK/functions.sh" "$NDMC" "$WAN_TEST_LOG" \
    "$WORK/down-signal-fail" "$REC_LOG" 1; then
    fail "deferred TERM after rejected down returned success"
fi
if grep -Fq 'interface ISP up' "$WAN_TEST_LOG"; then
    fail "rejected down was incorrectly compensated after TERM"
fi

# Automatic recovery switched off from the Panel: classify, but never act,
# and do not accumulate failures that would fire right after re-enabling.
: > "$WAN_TEST_LOG"
rm -rf "$REC_DIR"; mkdir -p "$REC_DIR"
WAN_GUARD_DISABLE_FILE="$WORK/wan-guard.disabled"
: > "$WAN_GUARD_DISABLE_FILE"
CONFIRM_FAILURES=1
DETAIL=test
wan_recover PHY_DOWN
[ "$ACTION" = DISABLED_BY_USER ] || fail "disabled guard has wrong action: $ACTION"
[ ! -s "$WAN_TEST_LOG" ] || fail "disabled guard touched the WAN interface"
[ "$(cat "$REC_DIR/fail_count")" = 0 ] || fail "disabled guard accumulated failures"
rm -f "$WAN_GUARD_DISABLE_FILE"
wan_recover PHY_DOWN
grep -Fq 'interface ISP down' "$WAN_TEST_LOG" || fail "re-enabled guard does not act"

# A busy router: one more try for RCI, and never two replies glued together.
sed -n '/^wg_rci_get()/,/^}/p' "$SOURCE" > "$WORK/rci.sh"
grep -q '^wg_rci_get()' "$WORK/rci.sh" || fail "missing wg_rci_get helper"
cat > "$WORK/curl" <<'SH'
#!/bin/sh
n=$(($(cat "$WAN_TEST_CALLS" 2>/dev/null || echo 0) + 1)); echo "$n" > "$WAN_TEST_CALLS"
case "$WAN_TEST_RCI:$n" in
    slow:1) exit 28 ;;
    slow:2) printf '{"ok":1}' ;;
    cut:1) printf '{"par'; exit 28 ;;
    cut:2) printf '{"ok":2}' ;;
    down:*) exit 7 ;;
    fast:*) printf '{"ok":0}' ;;
esac
SH
chmod +x "$WORK/curl"
WAN_TEST_CALLS="$WORK/calls"; export WAN_TEST_CALLS
for c in 'fast|{"ok":0}|1' 'slow|{"ok":1}|2' 'cut|{"ok":2}|2' 'down||2'; do
    IFS='|' read -r mode want calls <<CASE
$c
CASE
    rm -f "$WAN_TEST_CALLS"
    got=$(WAN_TEST_RCI=$mode CURL="$WORK/curl" sh -c 'vward_uptime_cs(){ :; }; vward_keenetic_timed(){ :; }; . "$1"; sleep(){ :; }; wg_rci_get http://rci/x' sh "$WORK/rci.sh")
    [ "$got" = "$want" ] && [ "$(cat "$WAN_TEST_CALLS")" = "$calls" ] ||
        fail "wg_rci_get $mode: got '$got' after $(cat "$WAN_TEST_CALLS") calls"
done

# Keenetic's RCI silent, the connection checked without it (fix.33.2, WP-B): carrier and an
# outside address up - the state stays, one journal line an episode, the misses counted; down -
# UTILITY_DEGRADED as before; VWARD_WAN_RCI_PROBES=0 - as before without checking.
sed -n -e '/^wg_rci_missing()/,/^}/p' -e '/^wg_num()/,/^}/p' "$SOURCE" > "$WORK/miss.sh"
grep -q '^wg_rci_missing()' "$WORK/miss.sh" || fail "missing wg_rci_missing helper"
mkdir -p "$WORK/net/eth3"
cat > "$WORK/ping" <<'SH'
#!/bin/sh
for a in "$@"; do last=$a; done
echo "$last" >> "$WAN_TEST_PINGS"
case " $WAN_TEST_UP " in *" $last "*) exit 0 ;; esac
exit 1
SH
chmod +x "$WORK/ping"
miss() {
    rm -f "$WORK/pings"
    WAN_TEST_UP=$1 WAN_TEST_PINGS="$WORK/pings" PING="$WORK/ping" ETH=eth3 VWARD_SYSFS_NET="$WORK/net" \
        STATE="$WORK/wstate" LOG="$WORK/wan.log" RCI_MISS="$WORK/miss" VERSION=t MODE=t \
        sh -c 'now(){ echo NOW; }
            wan_recover(){ echo "recover:$1" >> "$WORK/recover"; }
            emit_state(){ echo "CLASS=$1"; echo "$2"; echo "$1" > "$STATE"; }
            . "$1"; wg_rci_missing "$2"' sh "$WORK/miss.sh" "$2"
}
export WORK
echo 1 > "$WORK/net/eth3/carrier"; echo HEALTHY > "$WORK/wstate"; rm -f "$WORK/wan.log" "$WORK/miss" "$WORK/recover"
out=$(miss "77.88.8.1" isp_rci_unavailable)
printf '%s\n' "$out" | grep -qx 'CLASS=HEALTHY' && [ "$(cat "$WORK/wstate")" = HEALTHY ] ||
    fail "RCI silent with the internet up must keep the state: $out"
[ "$(cat "$WORK/pings")" = "$(printf '1.0.0.1\n77.88.8.1')" ] || fail "the second address is tried when the first is silent"
miss "1.0.0.1" internet_rci_unavailable >/dev/null
[ "$(cat "$WORK/pings")" = 1.0.0.1 ] || fail "one answering address is enough"
[ "$(cat "$WORK/miss")" = 2 ] && [ "$(grep -c 'rci_unavailable reason=isp_rci_unavailable probes=ok class_kept=HEALTHY' "$WORK/wan.log")" = 1 ] &&
    [ "$(wc -l < "$WORK/wan.log")" = 1 ] || fail "one journal line an episode, the misses counted"
[ "$(cat "$WORK/recover")" = "$(printf 'recover:UTILITY_DEGRADED\nrecover:UTILITY_DEGRADED')" ] || fail "the recovery is reset as before"
out=$(miss "" isp_rci_unavailable)
printf '%s\n' "$out" | grep -qx 'CLASS=UTILITY_DEGRADED' && printf '%s\n' "$out" | grep -q 'reason=isp_rci_unavailable probes=fail carrier=1 ping_cf=1 ping_ya=1' ||
    fail "RCI silent and nothing answering must stay UTILITY_DEGRADED: $out"
echo HEALTHY > "$WORK/wstate"; echo 0 > "$WORK/net/eth3/carrier"
miss "1.0.0.1 77.88.8.1" isp_rci_unavailable | grep -qx 'CLASS=UTILITY_DEGRADED' || fail "no carrier is not a working connection"
echo 1 > "$WORK/net/eth3/carrier"; echo HEALTHY > "$WORK/wstate"
out=$(VWARD_WAN_RCI_PROBES=0 miss "1.0.0.1" isp_rci_unavailable)
printf '%s\n' "$out" | grep -qx 'CLASS=UTILITY_DEGRADED' && [ ! -e "$WORK/pings" ] || fail "VWARD_WAN_RCI_PROBES=0 must keep the old way: $out"
grep -Fq 'printf '"'"'%s rci_back misses=%s\n'"'"'' "$SOURCE" || fail "the end of an episode must be journaled"

# Run WAN Guard's normal entry point with local copies of its fixed paths.
FIXTURE="$WORK/guard"
mkdir -p "$FIXTURE/opt/bin" "$FIXTURE/opt/var/log" "$FIXTURE/tmp" "$FIXTURE/net/eth3"
sed -e "s|/tmp/vward-|$FIXTURE/tmp/vward-|g" \
    -e "s|/opt/|$FIXTURE/opt/|g" \
    -e "s|/sys/class/net|$FIXTURE/net|g" \
    -e "s|/proc/uptime|$FIXTURE/uptime|g" "$SOURCE" > "$FIXTURE/guard.sh"
cat > "$FIXTURE/profile.sh" <<'SH'
vward_profile_load() {
    VWARD_WAN_INTERFACE=Uplink7
    VWARD_WAN_DEVICE=eth3
    VWARD_RCI_BASE=http://mock-rci
}
vward_component_gate() { :; }
vward_agent_acts() { [ "$WAN_TEST_MODE" = act ]; }
sleep() { :; }
SH
printf '. "%s"\n' "$ROOT/components/runtime/lib/vward-runtime-admission.sh" > "$FIXTURE/admission.sh"
cat >> "$FIXTURE/admission.sh" <<'SH'
vward_admission_enter() { :; }
vward_admission_leave() { :; }
vward_agent_acts() { [ "$WAN_TEST_MODE" = act ]; }
SH
printf '. "%s"\n' "$WORK/admin-fixture.sh" >> "$FIXTURE/profile.sh"
cat > "$FIXTURE/opt/bin/curl" <<'SH'
#!/bin/sh
for arg in "$@"; do url=$arg; done
case "$url" in
    */show/interface?name=Uplink7) printf '%s\n' "$ISP_REPLY" ;;
    */show/internet/status) printf '%s\n' "$NET_REPLY" ;;
    *) exit 1 ;;
esac
SH
JQ_BIN=$(command -v jq) || fail "jq is required for the WAN Guard RCI fixture"
ln -s "$JQ_BIN" "$FIXTURE/opt/bin/jq"
cp "$WORK/ping" "$FIXTURE/opt/bin/ping"
chmod +x "$FIXTURE/opt/bin/curl" "$FIXTURE/opt/bin/ping"
printf 'CONFIRM_FAILURES=3\n' > "$FIXTURE/config"
printf '3600.00 3600.00\n' > "$FIXTURE/uptime"
printf 'up\n' > "$FIXTURE/net/eth3/operstate"

guard() {
    ISP_REPLY=$1 NET_REPLY=$2 WAN_TEST_MODE=$3 WAN_TEST_PROFILE_IFACE=Uplink7 \
        WAN_TEST_UP="192.0.2.1 1.0.0.1 77.88.8.1" WAN_TEST_PINGS="$FIXTURE/pings" \
        VWARD_PROFILE_LIB="$FIXTURE/profile.sh" VWARD_ADMISSION_LIB="$FIXTURE/admission.sh" VWARD_ROOT_PREFIX="$FIXTURE" \
        VWARD_WAN_GUARD_CONF="$FIXTURE/config" VWARD_WAN_RCI_MISS="$FIXTURE/tmp/miss" \
        NDMC="$NDMC" sh "$FIXTURE/guard.sh"
}

ISP_OK='{"link":"up","port":{"link":"up"},"address":"192.0.2.10","defaultgw":true,"summary":{"layer":{"ipv4":"running"}}}'
NET_OK='{"gateway":{"address":"192.0.2.1"},"gateway-accessible":true,"dns-accessible":true,"internet":true}'
printf '1\n' > "$FIXTURE/net/eth3/carrier"
: > "$WAN_TEST_LOG"
guard "$ISP_OK" "$NET_OK" act | grep -qx 'CLASS=HEALTHY' || fail "complete RCI and working WAN must be healthy"

check_no_action() {
    for mode in observe act; do
        # More observations than the confirmation threshold.
        for sample in 1 2 3 4; do
            out=$(guard "$1" "$2" "$mode") || fail "WAN Guard did not finish: $3"
            printf '%s\n' "$out" | grep -qx 'ACTION=NONE' ||
                fail "$3 ($mode, sample $sample) authorized recovery: $out"
        done
    done
    [ ! -s "$WAN_TEST_LOG" ] || fail "$3 reached the WAN writer"
    [ "$(cat "$FIXTURE/tmp/vward-wan-guard-recovery/fail_count")" = 0 ] ||
        fail "$3 accumulated a failure"
}

check_no_action '{}' "$NET_OK" "empty interface object"
check_no_action '{"link":"up","port":{}}' "$NET_OK" "partial interface object"
check_no_action '{"error":"unsupported interface"}' "$NET_OK" "interface error object"
check_no_action '{"link":"up","port":"up"}' "$NET_OK" "wrong port type"
check_no_action '{"link":"up","port":{"link":"up"},"address":"192.0.2.10","summary":{"layer":{"ipv4":"running"}}}' "$NET_OK" "missing default route flag"
check_no_action '{"link":"up","port":{"link":"up"},"address":"192.0.2.10","defaultgw":true}' "$NET_OK" "missing IPv4 state"
check_no_action '{"link":"up","port":{"link":"up"},"address":"192.0.2.10","defaultgw":false,"summary":{"layer":{"ipv4":""}}}' "$NET_OK" "empty IPv4 state"
check_no_action '{"link":"up","port":{"link":"up"},"address":"192.0.2.10","defaultgw":false,"summary":{"layer":{"ipv4":true}}}' "$NET_OK" "wrong IPv4 state type"
check_no_action '{"link":"up","port":{"link":"up"},"defaultgw":true,"summary":{"layer":{"ipv4":"running"}}}' "$NET_OK" "missing address with reported working IPv4"
check_no_action '{"link":"up","port":{"link":"up"},"address":"192.0.2.10","defaultgw":true,"summary":{"layer":{"ipv4":"unexpected"}}}' "$NET_OK" "unknown IPv4 state with a working WAN"
check_no_action '{"link":"up","port":{"link":"up"},"address":null,"defaultgw":true,"summary":{"layer":{"ipv4":"running"}}}' "$NET_OK" "null address with reported working IPv4"
check_no_action '{"link":"up","port":{"link":"up"},"address":"","defaultgw":true,"summary":{"layer":{"ipv4":"running"}}}' "$NET_OK" "empty address with reported working IPv4"
check_no_action '{"link":"up","port":{"link":"up"},"connected":"yes\u001fdown","defaultgw":true,"address":"192.0.2.10","summary":{"layer":{"ipv4":"running"}}}' "$NET_OK" "interface record delimiter"
check_no_action "$ISP_OK" '{}' "empty internet status object"
check_no_action "$ISP_OK" '{"internet":true}' "partial internet status object"
check_no_action "$ISP_OK" '{"error":"unavailable"}' "internet status error object"
check_no_action "$ISP_OK" '{"gateway":{"address":3},"gateway-accessible":true,"dns-accessible":true,"internet":true}' "wrong gateway address type"
check_no_action "$ISP_OK" '{"gateway":{"address":"192.0.2.1\n"},"gateway-accessible":true,"dns-accessible":true,"internet":true}' "internet status record newline"
check_no_action "$ISP_OK" "$NET_OK {}" "multiple JSON documents"
check_no_action "$ISP_OK" "$NET_OK {broken" "malformed trailing JSON"

printf 'unknown\n' > "$FIXTURE/net/eth3/carrier"
check_no_action "$ISP_OK" "$NET_OK" "unknown carrier"
rm "$FIXTURE/net/eth3/carrier"
check_no_action "$ISP_OK" "$NET_OK" "unreadable carrier"

printf '1\n' > "$FIXTURE/net/eth3/carrier"
ISP_NO_DHCP='{"link":"up","port":{"link":"up"},"defaultgw":false,"summary":{"layer":{"ipv4":"stopped"}}}'
for sample in 1 2 3; do
    out=$(guard "$ISP_NO_DHCP" "$NET_OK" observe)
done
printf '%s\n' "$out" | grep -qx 'CLASS=DHCP_FAILURE' || fail "explicit DHCP failure must remain actionable: $out"
printf '%s\n' "$out" | grep -qx 'ACTION=WOULD_DHCP_RENEW' || fail "observation mode must only propose DHCP renewal: $out"
[ ! -s "$WAN_TEST_LOG" ] || fail "observation mode reached the DHCP writer"

printf '0\n' > "$FIXTURE/net/eth3/carrier"
ISP_DOWN='{"link":"down","port":{"link":"down"}}'
NET_DOWN='{"gateway-accessible":false,"dns-accessible":false,"internet":false}'
for sample in 1 2 3; do
    out=$(guard "$ISP_DOWN" "$NET_DOWN" observe)
done
printf '%s\n' "$out" | grep -qx 'CLASS=PHY_DOWN' || fail "confirmed carrier loss must remain PHY_DOWN: $out"
printf '%s\n' "$out" | grep -qx 'ACTION=WOULD_WAN_BOUNCE' || fail "observation mode must only propose WAN bounce: $out"
[ ! -s "$WAN_TEST_LOG" ] || fail "observation mode reached the WAN writer"
out=$(guard "$ISP_DOWN" "$NET_DOWN" act)
printf '%s\n' "$out" | grep -qx 'ACTION=WAN_BOUNCE' || fail "confirmed carrier loss in action mode must bounce: $out"
[ "$(cat "$WAN_TEST_LOG")" = "$(printf '%s\n' '-c interface Uplink7 down' '-c interface Uplink7 up')" ] ||
    fail "confirmed carrier loss must request one down and one up on the configured interface"

echo WAN_GUARD_RECOVERY=PASS
