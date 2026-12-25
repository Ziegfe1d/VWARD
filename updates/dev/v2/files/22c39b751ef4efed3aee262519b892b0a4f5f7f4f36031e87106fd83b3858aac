#!/bin/sh

VWARD_PROFILE_LIB=${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}
[ -r "$VWARD_PROFILE_LIB" ] || exit 1
. "$VWARD_PROFILE_LIB"
RESOLVER_PROVIDER=0
if ! vward_profile_load; then
    [ "${VWARD_EXPLICIT_PROVIDER_TEST:-0}" = 1 ] && command -v vward_provider_profile_load >/dev/null 2>&1 && vward_provider_profile_load || exit 1
    RESOLVER_PROVIDER=1
fi


PATH=/opt/bin:/opt/sbin:/usr/sbin:/usr/bin:/sbin:/bin
export PATH

HOST="$1"

DNS1="$VWARD_PROBE_DNS"
DNS2="${ADAPTIVE_DNS2:-149.112.112.10}"

[ -n "$HOST" ] || exit 1


has_ipv4_answer()
{
    awk '
        /^Name:/ {
            answer=1
            next
        }

        answer &&
        /^Address [0-9]+:/ &&
        $3 ~ /^[0-9]+\./ {
            found=1
        }

        END {
            exit found ? 0 : 1
        }
    '
}


try_dns()
{
    SERVER="$1"

    OUT=$(nslookup "$HOST" "$SERVER" 2>/dev/null)

    if printf '%s\n' "$OUT" | has_ipv4_answer; then
        printf '%s\n' "$OUT"
        return 0
    fi

    return 1
}


try_dns "$DNS1" && exit 0
[ "$RESOLVER_PROVIDER" = 1 ] || { try_dns "$DNS2" && exit 0; }

exit 1
