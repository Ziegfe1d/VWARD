#!/bin/sh
set -u

ROOT="$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)"
WORK="$(mktemp -d "${TMPDIR:-/tmp}/vward-signal-traps.XXXXXX")"
trap 'rm -rf "$WORK"' EXIT
trap 'exit 1' HUP INT TERM

fail(){ echo "FAIL: $*" >&2; exit 1; }

FILES="$(find "$ROOT/components" "$ROOT/web/cgi-bin" -type f \
    \( -name '*.sh' -o -name '*.cgi' -o -path '*/init.d/*' \) | sort)"

BAD="$WORK/combined-traps.txt"
: > "$BAD"
for FILE in $FILES; do
    awk '
        # Resetting signal dispositions is not installing a cleanup handler.
        /^[[:space:]]*trap[[:space:]]+-[[:space:]]+(EXIT|HUP|INT|TERM|0|1|2|15)([[:space:]]+(EXIT|HUP|INT|TERM|0|1|2|15))*[[:space:]]*$/ { next }
        /trap / && /EXIT|[[:space:]]0([[:space:]]|$)/ && /INT|TERM|HUP|[[:space:]][12]([[:space:]]|$)|[[:space:]]15([[:space:]]|$)/ {
            print FILENAME ":" FNR ":" $0
        }
    ' "$FILE" >> "$BAD"
done

[ ! -s "$BAD" ] || {
    cat "$BAD" >&2
    fail "cleanup and terminating signals share a trap; caught signals can resume execution"
}

# Prove the required shell behavior: signal handler exits, then EXIT cleanup
# runs exactly once, and protected work after the signal is never reached.
cat > "$WORK/probe.sh" <<'SH'
#!/bin/sh
cleanup(){ echo CLEANUP; }
trap cleanup EXIT
trap 'exit 73' HUP INT TERM
kill -TERM "$$"
echo CONTINUED
SH

PROBE_OUT="$(sh "$WORK/probe.sh" 2>&1)"
PROBE_RC=$?
[ "$PROBE_RC" -eq 73 ] || fail "terminating signal probe rc=$PROBE_RC"
[ "$PROBE_OUT" = CLEANUP ] || fail "terminating signal probe continued or cleaned incorrectly: $PROBE_OUT"

# The engine handoff resets traps before explicit cleanup and exec. A reset
# must retain the default terminating action; it is not a combined handler.
cat > "$WORK/reset-probe.sh" <<'SH'
#!/bin/sh
trap 'echo OLD_CLEANUP' EXIT
trap 'echo OLD_SIGNAL' HUP INT TERM
trap - EXIT HUP INT TERM
kill -TERM "$$"
echo CONTINUED
SH
RESET_OUT="$(sh "$WORK/reset-probe.sh" 2>/dev/null)"
RESET_RC=$?
[ "$RESET_RC" -eq 143 ] || fail "reset signal probe rc=$RESET_RC"
[ -z "$RESET_OUT" ] || fail "reset signal probe continued or invoked old trap: $RESET_OUT"

# Exercise the real setup proof (a subshell), not only the generic trap above.
# Signal the proof itself from its child; $$ inside a subshell may refer to
# the calling shell. No native router requests are made by this fixture.
cat > "$WORK/native-probe.sh" <<'SH'
#!/bin/sh
. "$1"
SIGNAL=$2
rm(){ echo CLEANUP; command rm "$@"; }
vward_setup_native_read(){
    echo READ
    sh -c 'kill -"$1" "$PPID"' native-probe "$SIGNAL"
    echo CONTINUED
    return 1
}
vward_setup_native_clear
SH

for SIGNAL in HUP INT TERM; do
    case "$SIGNAL" in HUP) EXPECT=129 ;; INT) EXPECT=130 ;; TERM) EXPECT=143 ;; esac
    NATIVE_TMP="$WORK/native-$SIGNAL"
    mkdir -p "$NATIVE_TMP" || fail "cannot create setup proof fixture"
    NATIVE_OUT="$(TMPDIR="$NATIVE_TMP" sh "$WORK/native-probe.sh" "$ROOT/components/runtime/lib/vward-device-profile.sh" "$SIGNAL" 2>&1)"
    NATIVE_RC=$?
    [ "$NATIVE_RC" -eq "$EXPECT" ] || fail "native proof $SIGNAL rc=$NATIVE_RC: $NATIVE_OUT"
    [ "$NATIVE_OUT" = "$(printf 'READ\nCLEANUP\n')" ] || fail "native proof $SIGNAL continued or cleaned incorrectly: $NATIVE_OUT"
    [ -z "$(ls -A "$NATIVE_TMP")" ] || fail "native proof $SIGNAL leaked temporary state"
done

echo TERMINATING_SIGNAL_TRAPS=PASS
