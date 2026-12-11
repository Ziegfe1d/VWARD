#!/bin/sh

set -u

SELF_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
. "$SELF_DIR/vward-update-common.sh"
vu_load_config

[ "$update_enabled" = 1 ] || exit "$VU_OK"

case "${1:-}" in
    --once) watch_once=1 ;;
    '') watch_once=0 ;;
    *) vu_die "$VU_CONFIG_ERROR" "Usage: vward-update-watch.sh [--once]" ;;
esac

process_pending() {
    [ -r "$VU_PENDING_DIR/pending.state" ] && [ -r "$VU_PENDING_DIR/manifest.json" ] || return "$VU_NO_UPDATE"
    priority=$(vu_pending_get priority 2>/dev/null || return "$VU_VERIFY_ERROR")
    first_seen=$(vu_pending_get first_seen_at 2>/dev/null || return "$VU_VERIFY_ERROR")
    vu_quarantine_matches "$VU_PENDING_DIR/manifest.json" && { vu_log WARN "Pending $priority update is quarantined"; return "$VU_QUARANTINED"; }
    vu_auto_allowed "$priority" || { vu_log INFO "Pending $priority update is not enabled for automatic apply"; return "$VU_OK"; }
    [ "$barrier_integration_ready" = 1 ] || { vu_log WARN "Automatic apply blocked: barrier integration is not ready"; return "$VU_DEFERRED"; }
    vu_schedule_ready "$priority" "$first_seen" || { vu_log INFO "Pending $priority update is waiting for its window"; return "$VU_DEFERRED"; }
    "$SELF_DIR/vward-update.sh" --apply-pending
}

# feed_note: whether the feed answered, for «Стабильность» in the Panel (updates download).
# The last answer kept when it fails: ok_at, then fail_at and the error.
feed_note() {
    [ "$feed_tried" = 1 ] || return 0
    # In RAM (owner 08.11: no USB write every 15 minutes); the Panel falls back to the old file.
    fn_file=${VWARD_UPDATE_FEED_STATE:-${VU_ROOT_PREFIX:-}/tmp/vward-update-feed.state}
    fn_ok=$(sed -n 's/^ok_at=\([0-9]*\)$/\1/p' "$fn_file" "$VU_STATE_DIR/feed.state" 2>/dev/null | tail -n 1)
    mkdir -p "${fn_file%/*}" 2>/dev/null || return 0
    if [ "$feed_reached" = 1 ]; then
        (umask 077; printf 'ok_at=%s\n' "$(date +%s)" > "$fn_file.$$") || return 0
    else
        (umask 077; printf 'ok_at=%s\nfail_at=%s\nfail_rc=%s\n' "$fn_ok" "$(date +%s)" "$1" > "$fn_file.$$") || return 0
    fi
    mv -f "$fn_file.$$" "$fn_file" 2>/dev/null || rm -f "$fn_file.$$"
}

run_once() {
    if recovery_phase=$(vu_recovery_phase); then
        feed_tried=0
        vu_log WARN "Update recovery required ($recovery_phase)"
        return "$VU_SAFETY_ERROR"
    fi
    [ -n "$manifest_url" ] || return "$VU_CONFIG_ERROR"
    feed_tried=1
    if [ -n "$VU_ROOT_PREFIX" ] && [ -n "${VWARD_TEST_WATCH_ATTEMPT_FILE:-}" ]; then
        attempts=$(cat "$VWARD_TEST_WATCH_ATTEMPT_FILE" 2>/dev/null || printf '0')
        attempts=$((attempts + 1))
        printf '%s\n' "$attempts" > "$VWARD_TEST_WATCH_ATTEMPT_FILE"
    fi
    mkdir -p "$VU_STAGING_DIR" || return "$VU_INSTALL_ERROR"
    local_manifest=$VU_STAGING_DIR/watcher-manifest.json
    headers=$VU_STAGING_DIR/watcher-headers.$$
    body=$local_manifest.part.$$
    # The per-file (v2) feed first; the full-package feed when a channel has none.
    feed_url=$(vu_v2_url 2>/dev/null || :)
    [ -n "$feed_url" ] || feed_url=$manifest_url
    etag=
    if [ "$(vu_state_get manifest_etag_url "$VU_STATE_DIR/watcher.state" 2>/dev/null || :)" = "$feed_url" ]; then
        etag=$(vu_state_get manifest_etag "$VU_STATE_DIR/watcher.state" 2>/dev/null || :)
    fi

    if [ -n "$VU_ROOT_PREFIX" ] && [ -n "${VWARD_TEST_HTTP_STATUS:-}" ]; then
        status=$VWARD_TEST_HTTP_STATUS
        : > "$headers"
        if [ "$status" = 200 ]; then
            cp "$VWARD_TEST_WATCH_MANIFEST" "$body" || return "$VU_VERIFY_ERROR"
            body_size=$(wc -c < "$body" | tr -d ' ')
            [ "$body_size" -le "$max_manifest_size" ] || { rm -f "$body"; return "$VU_VERIFY_ERROR"; }
            [ -z "${VWARD_TEST_ETAG:-}" ] || printf 'ETag: %s\r\n' "$VWARD_TEST_ETAG" > "$headers"
        else
            : > "$body"
        fi
    else
        curl_args="--silent --show-error --location --proto =https --tlsv1.2 --connect-timeout 15 --max-time 60 --max-filesize $max_manifest_size"
        if [ -n "$etag" ]; then
            status=$(vu_curl $curl_args --dump-header "$headers" --output "$body" --write-out '%{http_code}' --header "If-None-Match: $etag" "$feed_url") || return "$VU_NETWORK_ERROR"
        else
            status=$(vu_curl $curl_args --dump-header "$headers" --output "$body" --write-out '%{http_code}' "$feed_url") || return "$VU_NETWORK_ERROR"
        fi
        status=$(printf '%s' "$status" | tail -c 3)
        if [ "$status" = 404 ] && [ "$feed_url" != "$manifest_url" ]; then
            feed_url=$manifest_url
            status=$(vu_curl $curl_args --dump-header "$headers" --output "$body" --write-out '%{http_code}' "$feed_url") || return "$VU_NETWORK_ERROR"
            status=$(printf '%s' "$status" | tail -c 3)
        fi
    fi

    case "$status" in 200|304) feed_reached=1 ;; esac
    case "$status" in
        304)
            rm -f "$headers" "$body"
            process_pending
            pending_result=$?
            case "$pending_result" in
                "$VU_NO_UPDATE") vu_log INFO "Manifest unchanged; no pending update"; return "$VU_OK" ;;
                "$VU_OK"|"$VU_DEFERRED"|"$VU_QUARANTINED") return "$pending_result" ;;
                "$VU_VERIFY_ERROR"|"$VU_COMPAT_ERROR")
                    rm -f "$VU_STATE_DIR/watcher.state"
                    vu_log WARN "Pending cache invalid; ETag cleared for normal-interval refetch"
                    return "$pending_result" ;;
                *) return "$pending_result" ;;
            esac
            ;;
        200) ;;
        408|425|429|5??) rm -f "$headers" "$body"; return "$VU_NETWORK_ERROR" ;;
        *) rm -f "$headers" "$body"; vu_log WARN "Manifest HTTP status: $status"; return "$VU_VERIFY_ERROR" ;;
    esac

    body_size=$(wc -c < "$body" | tr -d ' ')
    [ "$body_size" -le "$max_manifest_size" ] || { rm -f "$headers" "$body"; return "$VU_VERIFY_ERROR"; }
    mv -f "$body" "$local_manifest" || return "$VU_INSTALL_ERROR"
    new_etag=$(sed -n 's/^[Ee][Tt][Aa][Gg]:[[:space:]]*//p' "$headers" | tr -d '\r' | tail -n 1)
    rm -f "$headers"

    VWARD_LOCAL_MANIFEST=$local_manifest "$SELF_DIR/vward-update.sh" --check
    check_rc=$?
    case "$check_rc" in
        "$VU_OK")
            [ -z "$new_etag" ] || { vu_state_set manifest_etag "$new_etag" "$VU_STATE_DIR/watcher.state" && vu_state_set manifest_etag_url "$feed_url" "$VU_STATE_DIR/watcher.state"; } || return "$VU_INSTALL_ERROR"
            rm -f "$local_manifest"
            process_pending
            return $? ;;
        "$VU_NO_UPDATE")
            [ -z "$new_etag" ] || { vu_state_set manifest_etag "$new_etag" "$VU_STATE_DIR/watcher.state" && vu_state_set manifest_etag_url "$feed_url" "$VU_STATE_DIR/watcher.state"; } || return "$VU_INSTALL_ERROR"
            rm -f "$local_manifest"
            vu_log INFO "Feed matches already installed update"
            return "$VU_OK" ;;
        "$VU_QUARANTINED")
            [ -z "$new_etag" ] || { vu_state_set manifest_etag "$new_etag" "$VU_STATE_DIR/watcher.state" && vu_state_set manifest_etag_url "$feed_url" "$VU_STATE_DIR/watcher.state"; } || return "$VU_INSTALL_ERROR"
            rm -f "$local_manifest"
            return "$VU_QUARANTINED" ;;
        *) rm -f "$local_manifest"; return "$check_rc" ;;
    esac
}

while :; do
    attempt=0
    delay=1
    result=$VU_OK
    feed_tried=0 feed_reached=0
    while :; do
        run_once
        result=$?
        [ "$result" -eq "$VU_NETWORK_ERROR" ] || break
        attempt=$((attempt + 1))
        [ "$attempt" -ge 4 ] && break
        sleep "$delay"
        delay=$((delay * 2))
    done
    # Recovery may have become necessary while the feed was being fetched.
    if [ "$feed_tried" = 1 ] && ! vu_recovery_phase >/dev/null; then
        feed_note "$result"
    fi
    [ "$watch_once" = 1 ] && exit "$result"
    sleep "$check_interval_seconds"
done
