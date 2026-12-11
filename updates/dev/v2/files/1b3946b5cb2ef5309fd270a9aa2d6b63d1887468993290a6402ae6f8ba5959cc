#!/bin/sh

PATH=/opt/bin:/opt/sbin:/usr/sbin:/usr/bin:/sbin:/bin
export PATH

VWARD_ADMISSION_LIB=${VWARD_ADMISSION_LIB:-/opt/lib/vward/vward-runtime-admission.sh}
[ -r "$VWARD_ADMISSION_LIB" ] || { echo "VWARD runtime admission library is unavailable" >&2; exit 1; }
. "$VWARD_ADMISSION_LIB"
vward_component_gate route-tools
# Daily work gives way to a busy router: it waits (a minute at a time, at most 2 hours)
# before it takes its admission slot, so an update is never held up by the wait.
command -v vward_defer >/dev/null 2>&1 || vward_defer() { return 1; }
while vward_defer route-hints-update; do sleep 60; done
vward_admission_enter route-hints-update || exit $?

VERSION="3.0"

DIR="/opt/etc/vward/route-engine"
STATE="/opt/var/lib/vward/route-hints"
CACHE="$STATE/sources"
DEST="$DIR/hints.conf"
CATALOG="$DIR/hints-catalog.tsv"
INCLUDES="$DIR/hints-includes.tsv"
LOG="/opt/var/log/vward-route-hints.log"
# Publish last attempts and copies for the Panel after building the catalog.
SOURCES_STATUS="${VWARD_ROUTE_SOURCES_STATUS:-/opt/var/lib/vward/route-sources.status}"
MAX_SOURCE_ARCHIVE_BYTES=${MAX_SOURCE_ARCHIVE_BYTES:-33554432}
MAX_SOURCE_UNPACKED_BYTES=${MAX_SOURCE_UNPACKED_BYTES:-67108864}
MAX_SOURCE_ARCHIVE_ENTRIES=${MAX_SOURCE_ARCHIVE_ENTRIES:-20000}

WORK="/tmp/vward-route-hints.$$"
SOURCE_CATALOG_READY=0
ITDOG_ARCH="$WORK/itdog.tar.gz"
V2_ARCH="$WORK/v2fly.tar.gz"

mkdir -p "$DIR" "$CACHE" "$WORK"

cleanup()
{
    vward_route_sources_publish "$SOURCES_STATUS" "$WORK/source-results.tsv" "$SOURCE_CATALOG_READY" || :
    rm -rf "${WORK:?}"
    vward_admission_leave 2>/dev/null || true
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

fetch()
{
    URL="$1"
    OUT="$2"
    LIMIT_BLOCKS=$(( (MAX_SOURCE_ARCHIVE_BYTES + 511) / 512 ))

    (
      ulimit -f "$LIMIT_BLOCKS" || exit 1
      # Through vward_fetch when the profile is here: curl crashes on HTTPS with Entware's
      # OpenSSL 3.5.5 on some MIPS routers; uclient-fetch with mbedTLS downloads then.
      command -v vward_fetch >/dev/null 2>&1 ||
          { [ ! -r "${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}" ] || . "${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}"; } 2>/dev/null
      G=curl; command -v vward_fetch >/dev/null 2>&1 && G=vward_fetch
      $G -4 -f -L \
        --connect-timeout 10 \
        --max-time 90 \
        --max-filesize "$MAX_SOURCE_ARCHIVE_BYTES" \
        -sS "$URL" -o "$OUT"
    ) || return 1
    SIZE="$(wc -c 2>/dev/null < "$OUT" | tr -d ' ')"
    case "$SIZE" in ''|*[!0-9]*) return 1 ;; esac
    [ "$SIZE" -le "$MAX_SOURCE_ARCHIVE_BYTES" ]
}

archive_validate()
{
    ARCH="$1"
    OUTDIR="$2"
    LIST="$OUTDIR/.vward-archive-list.$$"
    VERBOSE="$OUTDIR/.vward-archive-verbose.$$"

    tar -tzf "$ARCH" > "$LIST" 2>/dev/null || { rm -f "$LIST" "$VERBOSE"; return 1; }
    tar -tvzf "$ARCH" > "$VERBOSE" 2>/dev/null || { rm -f "$LIST" "$VERBOSE"; return 1; }
    awk -v max_entries="${MAX_SOURCE_ARCHIVE_ENTRIES:-20000}" '
      $0=="" || $0==".." || $0 ~ /^\// || $0 ~ /^\.\.\// || $0 ~ /\/\.\.\// || $0 ~ /\/\.\.$/ {exit 1}
      {n++} END {if (n>max_entries) exit 1}
    ' "$LIST" || { rm -f "$LIST" "$VERBOSE"; return 1; }
    awk -v max_bytes="${MAX_SOURCE_UNPACKED_BYTES:-67108864}" '
      substr($0,1,1)!="-" && substr($0,1,1)!="d" {exit 1}
      $3 !~ /^[0-9]+$/ {exit 1}
      {sum += $3} END {if (sum>max_bytes) exit 1}
    ' "$VERBOSE" || { rm -f "$LIST" "$VERBOSE"; return 1; }
    rm -f "$LIST" "$VERBOSE"
}

extract_archive()
{
    ARCH="$1"
    OUTDIR="$2"

    mkdir -p "$OUTDIR" || return 1
    archive_validate "$ARCH" "$OUTDIR" || return 1
    tar -xzf "$ARCH" -C "$OUTDIR" >/dev/null 2>&1
}

category_name()
{
    basename "$1" |
    sed 's/\.[^.]*$//' |
    tr '[:upper:]' '[:lower:]'
}

normalize_domains()
{
    awk '
    {
        gsub(/\r/,"")
        gsub(/^[ \t]+|[ \t]+$/,"")

        if ($0=="" || substr($0,1,1)=="#")
            next

        split($0,a,/[ \t]+/)
        d=tolower(a[1])

        if (d ~ /^include:/ ||
            d ~ /^keyword:/ ||
            d ~ /^regexp:/)
            next

        sub(/^domain:/,"",d)
        sub(/^full:/,"",d)
        sub(/^\*\./,"",d)
        sub(/^\./,"",d)
        sub(/\.$/,"",d)

        if (d ~ /^[a-z0-9_-]+(\.[a-z0-9_-]+)*$/)
            print d
    }'
}

update_itdog()
{
    TMP="$WORK/itdog.tsv"

    if ! fetch \
      "https://codeload.github.com/itdoginfo/allow-domains/tar.gz/refs/heads/main" \
      "$ITDOG_ARCH"; then
        echo "SOURCE_ITDOG=UNAVAILABLE"
        return 1
    fi

    if ! extract_archive "$ITDOG_ARCH" "$WORK/itdog"; then
        echo "SOURCE_ITDOG=EXTRACT_FAILED"
        return 1
    fi

    : > "$TMP"
    COUNT_FILES=0

    find "$WORK/itdog" -type f -name '*.lst' 2>/dev/null |
    while IFS= read -r FILE; do
        case "$FILE" in
            */Subnets/*) continue ;;
        esac

        CAT="$(category_name "$FILE")"
        [ -n "$CAT" ] || continue

        normalize_domains < "$FILE" |
        awk -v s="itdog" -v c="$CAT" '
            NF { print $0 "|" s "|" c }
        ' >> "$TMP"
    done

    sort -u "$TMP" > "$TMP.sorted" &&
    mv "$TMP.sorted" "$TMP" || rm -f "$TMP.sorted"
    COUNT="$(wc -l 2>/dev/null < "$TMP")"
    [ -n "$COUNT" ] || COUNT=0

    if [ "$COUNT" -lt 100 ]; then
        echo "SOURCE_ITDOG=BAD_COUNT:$COUNT"
        return 1
    fi

    SOURCE_EQUAL=0
    ! cmp -s "$TMP" "$CACHE/itdog.tsv" || SOURCE_EQUAL=1
    cp "$TMP" "$CACHE/itdog.tsv.new" || return 1
    mv "$CACHE/itdog.tsv.new" "$CACHE/itdog.tsv" || return 1

    echo "SOURCE_ITDOG=OK:$COUNT"
    return 0
}

update_v2fly()
{
    TMP="$WORK/v2fly.tsv"
    INC="$WORK/v2fly-includes.tsv"

    if ! fetch \
      "https://codeload.github.com/v2fly/domain-list-community/tar.gz/refs/heads/master" \
      "$V2_ARCH"; then
        echo "SOURCE_V2FLY=UNAVAILABLE"
        return 1
    fi

    if ! extract_archive "$V2_ARCH" "$WORK/v2fly"; then
        echo "SOURCE_V2FLY=EXTRACT_FAILED"
        return 1
    fi

    DATA=""
    for ROOT in "$WORK"/v2fly/*; do
        [ -d "$ROOT/data" ] || continue
        DATA="$ROOT/data"
        break
    done

    [ -n "$DATA" ] || {
        echo "SOURCE_V2FLY=NO_DATA"
        return 1
    }

    : > "$TMP"
    : > "$INC"

    for FILE in "$DATA"/*; do
        [ -f "$FILE" ] || continue

        CAT="$(category_name "$FILE")"
        [ -n "$CAT" ] || continue

        normalize_domains < "$FILE" |
        awk -v s="v2fly" -v c="$CAT" '
            NF { print $0 "|" s "|" c }
        ' >> "$TMP"

        awk -v p="$CAT" '
        {
            gsub(/\r/,"")
            gsub(/^[ \t]+|[ \t]+$/,"")

            if (tolower($0) ~ /^include:/) {
                x=tolower($0)
                sub(/^include:/,"",x)
                split(x,a,/[ \t]+/)
                if (a[1] ~ /^[a-z0-9_.-]+$/)
                    print "v2fly|" p "|" a[1]
            }
        }' "$FILE" >> "$INC"
    done

    sort -u "$TMP" > "$TMP.sorted" &&
    mv "$TMP.sorted" "$TMP" || rm -f "$TMP.sorted"
    sort -u "$INC" > "$INC.sorted" &&
    mv "$INC.sorted" "$INC" || rm -f "$INC.sorted"

    COUNT="$(wc -l 2>/dev/null < "$TMP")"
    CATS="$(awk -F'|' '{print $3}' "$TMP" | sort -u | wc -l)"
    [ -n "$COUNT" ] || COUNT=0
    [ -n "$CATS" ] || CATS=0

    if [ "$COUNT" -lt 1000 ] || [ "$CATS" -lt 100 ]; then
        echo "SOURCE_V2FLY=BAD_COUNT:domains=$COUNT categories=$CATS"
        return 1
    fi

    SOURCE_EQUAL=0
    if cmp -s "$TMP" "$CACHE/v2fly.tsv" && cmp -s "$INC" "$CACHE/v2fly-includes.tsv"; then SOURCE_EQUAL=1; fi
    cp "$TMP" "$CACHE/v2fly.tsv.new" || return 1
    mv "$CACHE/v2fly.tsv.new" "$CACHE/v2fly.tsv" || return 1

    cp "$INC" "$CACHE/v2fly-includes.tsv.new" || return 1
    mv "$CACHE/v2fly-includes.tsv.new" "$CACHE/v2fly-includes.tsv" || return 1

    echo "SOURCE_V2FLY=OK:domains=$COUNT categories=$CATS"
    return 0
}

# update_text_list ID URL CATEGORY MIN: a plain list of domains, one per line.
update_text_list()
{
    TMP="$WORK/$1.tsv"
    if ! fetch "$2" "$WORK/$1.raw"; then
        echo "SOURCE_$1=UNAVAILABLE"
        return 1
    fi
    normalize_domains < "$WORK/$1.raw" |
        awk -v s="$1" -v c="$3" 'index($0, ".") { print $0 "|" s "|" c }' | sort -u > "$TMP"
    COUNT="$(wc -l 2>/dev/null < "$TMP")"
    [ -n "$COUNT" ] || COUNT=0
    if [ "$COUNT" -lt "$4" ]; then
        echo "SOURCE_$1=BAD_COUNT:$COUNT"
        return 1
    fi
    SOURCE_EQUAL=0
    ! cmp -s "$TMP" "$CACHE/$1.tsv" || SOURCE_EQUAL=1
    cp "$TMP" "$CACHE/$1.tsv.new" && mv "$CACHE/$1.tsv.new" "$CACHE/$1.tsv" || return 1
    echo "SOURCE_$1=OK:$COUNT"
}

# source_status ID ok|fail: the result, with what the cache keeps (a failed
# source goes on with its last good copy).
source_status()
{
    ss_n=0 ss_copy=missing ss_result=$2
    if [ -s "$CACHE/$1.tsv" ]; then
        ss_n="$(wc -l < "$CACHE/$1.tsv" | tr -d ' ')"
        ss_copy=retained
    fi
    [ "$ss_result:${SOURCE_EQUAL:-0}" != ok:1 ] || ss_result=unchanged
    printf '%s|%s|%s|%s|%s\n' "$1" "$(date +%s)" "$ss_result" "$ss_n" "$ss_copy" >> "$WORK/source-results.tsv"
}

if update_itdog; then source_status itdog ok; else source_status itdog fail; fi
if update_v2fly; then source_status v2fly ok; else source_status v2fly fail; fi
# Services that refuse Russian addresses themselves (Re:filter community) and the
# community list of blocked domains (antifilter): small lists, hints only - the
# engine still checks every domain on this provider before any route.
if update_text_list refilter "https://raw.githubusercontent.com/1andrevich/Re-filter-lists/main/community.lst" refilter-community 100; then
    source_status refilter ok; else source_status refilter fail; fi
if update_text_list antifilter "https://community.antifilter.download/list/domains.lst" antifilter-community 50; then
    source_status antifilter ok; else source_status antifilter fail; fi

MERGED="$WORK/merged.tsv"
INC_MERGED="$WORK/includes.tsv"

: > "$MERGED"
: > "$INC_MERGED"

for FILE in "$CACHE/itdog.tsv" "$CACHE/v2fly.tsv" "$CACHE/refilter.tsv" "$CACHE/antifilter.tsv"; do
    [ -s "$FILE" ] || continue
    cat "$FILE" >> "$MERGED"
done

[ -s "$CACHE/v2fly-includes.tsv" ] &&
    cat "$CACHE/v2fly-includes.tsv" >> "$INC_MERGED"

sort -u "$MERGED" > "$MERGED.sorted" &&
mv "$MERGED.sorted" "$MERGED" || rm -f "$MERGED.sorted"

sort -u "$INC_MERGED" > "$INC_MERGED.sorted" &&
mv "$INC_MERGED.sorted" "$INC_MERGED" || rm -f "$INC_MERGED.sorted"

TOTAL_ROWS="$(wc -l 2>/dev/null < "$MERGED")"
TOTAL_DOMAINS="$(cut -d'|' -f1 "$MERGED" | sort -u | wc -l)"
TOTAL_CATS="$(cut -d'|' -f3 "$MERGED" | sort -u | wc -l)"
[ -n "$TOTAL_ROWS" ] || TOTAL_ROWS=0
[ -n "$TOTAL_DOMAINS" ] || TOTAL_DOMAINS=0
[ -n "$TOTAL_CATS" ] || TOTAL_CATS=0

if [ "$TOTAL_DOMAINS" -lt 1000 ]; then
    echo "ERROR=NO_HEALTHY_DOMAIN_CATALOG"
    exit 4
fi

cut -d'|' -f1 "$MERGED" | sort -u > "$WORK/hints.conf"

cp "$MERGED" "$CATALOG.new" || exit 5
mv "$CATALOG.new" "$CATALOG" || exit 6

cp "$INC_MERGED" "$INCLUDES.new" || exit 7
mv "$INCLUDES.new" "$INCLUDES" || exit 8

cp "$WORK/hints.conf" "$DEST.new" || exit 9
mv "$DEST.new" "$DEST" || exit 10
SOURCE_CATALOG_READY=1

echo "$(date '+%Y-%m-%d %H:%M:%S')|OK|version=$VERSION|rows=$TOTAL_ROWS|domains=$TOTAL_DOMAINS|categories=$TOTAL_CATS" \
>> "$LOG"

echo "HINTS_UPDATE_VERSION=$VERSION"
echo "DOMAIN_ROWS=$TOTAL_ROWS"
echo "UNIQUE_DOMAINS=$TOTAL_DOMAINS"
echo "CATEGORIES=$TOTAL_CATS"
echo "MODE=DYNAMIC_ALL_LISTS"
