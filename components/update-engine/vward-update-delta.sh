#!/bin/sh

# VWARD Update Engine 2: per-file (delta) updates and engine self-update.
#
# A schema-2 manifest signs the whole desired state: every program file with its
# sha256, size, mode and component, and the engine's own files.  The router
# compares that list with its files, downloads only the files that differ (each
# checked against its signed sha256), and backs up and replaces only them.
# A newer engine goes into the inactive A/B slot, passes a self-test and becomes
# current; the previous slot stays for --engine-revert.
# Sourced after vward-update-hardening.sh.

# ---------- Feed ----------

# The v2 feed sits next to the v1 manifest:
# .../updates/<channel>/update-manifest.json -> .../updates/<channel>/v2/manifest.json
vu_v2_url() {
    if [ -n "$manifest_v2_url" ]; then
        printf '%s\n' "$manifest_v2_url"
        return 0
    fi
    case "$manifest_url" in
        https://*/update-manifest.json) printf '%s\n' "${manifest_url%/update-manifest.json}/v2/manifest.json" ;;
        *) return 1 ;;
    esac
}

vu_manifest_schema() { jq -r '.signed.schema // empty' "$1" 2>/dev/null; }

# Target rules for engine 2: VWARD's own program places only, never the updater
# slots or user configuration.  Which component owns a target is checked
# against the signed component registry as before.
vu_safe_target() {
    target=$1
    case "$target" in *../*|*/..|*/./*|*//*|*[!A-Za-z0-9/._-]*) return 1 ;; esac
    case "$target" in
        /opt/share/vward/updater|/opt/share/vward/updater/*) return 1 ;;
        /opt/bin/vward-*|/opt/lib/vward/*|/opt/share/vward/*|/opt/etc/init.d/S[0-9][0-9]vward-*|/opt/etc/init.d/S90crond) return 0 ;;
    esac
    return 1
}

vu_target_mode_allowed() {
    case "$2" in 0644|0755) return 0 ;; esac
    return 1
}

# Hex digest and file-name checks without jq regular expressions (Entware jq has none).
VU_JQ_V2_DEFS='
  def hex64: type == "string" and length == 64 and (explode | all(. >= 48 and . <= 57 or . >= 97 and . <= 102));
  def count: type == "number" and . >= 0 and . == floor;
  def dns_candidate_version: type == "string" and length <= 32 and
    (split(".") | length == 3 and all(.[];
      length > 0 and (length == 1 or .[0:1] != "0") and (explode | all(. >= 48 and . <= 57))));
  def component_candidates_valid:
    if (has("component_candidates") | not) then true
    else . as $m | .component_candidates |
      type == "array" and length > 0 and length <= 4 and
      (map(.arch) | length == (unique | length)) and
      all(.[]; . as $c |
        (keys == ["arch","id","sha256","target","version"]) and .id == "vward-dns" and
        (.arch | IN("amd64","arm64","mips","mipsle")) and (.version | dns_candidate_version) and
        (.sha256 | hex64) and
        (.target == ("/opt/share/vward/dns-media/vward-dns-linux-" + .arch)) and
        any($m.files[]; .target == $c.target and .sha256 == $c.sha256 and
          .component == "runtime" and .mode == "0755" and .size > 0))
    end;
  def core_delivery_valid:
    if (has("routing_core") | not) then true
    else .routing_core |
      type == "array" and length == 3 and
      ((map(.arch) | sort) == ["arm64","mips","mipsle"]) and
      ((map(.version) | unique | length) == 1) and
      all(.[]; (keys == ["arch","gz_sha256","gz_size","raw_sha256","raw_size","version"]) and
        (.version | dns_candidate_version) and (.gz_sha256 | hex64) and (.raw_sha256 | hex64) and
        (.gz_size | count and . > 0 and . <= 4194304) and (.raw_size | count and . > 0 and . <= 16777216))
    end;
  def fname: type == "string" and length > 0 and length <= 64 and
    (explode | all(. >= 48 and . <= 57 or . >= 65 and . <= 90 or . >= 97 and . <= 122 or . == 45 or . == 46 or . == 95));
'

vu_manifest_validate_v2() {
    manifest=$1
    jq -e "$VU_JQ_V2_DEFS"'
      type == "object" and
      (.signed | type == "object") and
      ((.signature | type) == "string" and (.signature | length) > 0) and
      (.signed.schema == 2) and
      (.signed.update_id | type == "string") and
      (.signed.sequence as $s | ($s | type) == "number" and $s >= 1 and $s == ($s | floor)) and
      (.signed.version | type == "string") and
      (.signed.channel | type == "string") and
      (.signed.priority | IN("ROUTINE", "IMPORTANT", "CRITICAL")) and
      (.signed.published_at | type == "string") and
      (.signed.min_updater_version | type == "string") and
      (.signed.files_base | type == "string" and startswith("https://") and endswith("/")) and
      (.signed.files | type == "array" and length > 0 and length <= 1000) and
      ([.signed.files[].target] | length == (unique | length)) and
      all(.signed.files[];
        (.target | type == "string" and startswith("/")) and (.sha256 | hex64) and (.size | count) and
        (.mode | IN("0644", "0755")) and (.component | type == "string" and length > 0)) and
      (.signed | component_candidates_valid and core_delivery_valid) and
      (.signed.engine | type == "object") and
      (.signed.engine.version | type == "string") and
      (.signed.engine.files | type == "array" and length > 0 and length <= 32) and
      ([.signed.engine.files[].name] | length == (unique | length)) and
      all(.signed.engine.files[]; (.name | fname) and (.sha256 | hex64) and (.size | count) and (.mode | IN("0644", "0755"))) and
      any(.signed.engine.files[]; .name == "vward-update.sh") and
      (.signed.compatibility.min_vward | type == "string") and
      (.signed.compatibility.max_vward | type == "string") and
      (.signed.affected_services | type == "array") and
      (.signed.health_profile | type == "string") and
      (.signed.requires_reboot | type == "boolean") and
      (.signed.rollback_policy | IN("automatic", "manual")) and
      (.signed.signature.algorithm == "Ed25519") and
      ((.signed.signature.key_id | type) == "string" and (.signed.signature.key_id | length) > 0)
    ' "$manifest" >/dev/null 2>&1 || return 1
    manifest_update_id=$(jq -r '.signed.update_id' "$manifest") || return 1
    case "$manifest_update_id" in ''|*[!A-Za-z0-9._-]*) return 1 ;; esac
    vu_semver_valid "$(jq -r '.signed.engine.version' "$manifest")" || return 1
    vd_floor=$(jq -r '.signed.min_updater_version' "$manifest") || return 1
    vu_semver_valid "$vd_floor" || return 1
    if ! vu_version_lt "$vd_floor" "$VU_CORE_DELIVERY_ENGINE_FLOOR"; then
        jq -e '.signed | has("routing_core")' "$manifest" >/dev/null || return 1
    fi
    total=$(jq '[.signed.files[].size] | add' "$manifest") || return 1
    [ "$total" -le "$max_unpacked_size" ]
}

# Either schema, the right checks for each.
vu_manifest_validate_any() {
    case "$(vu_manifest_schema "$1")" in
        2) vu_manifest_validate_v2 "$1" ;;
        1) vu_manifest_validate "$1" ;;
        *) return 1 ;;
    esac
}

# Only artifacts matching the router's native userspace architecture are eligible.
vu_dns_arch() {
    case "$(uname -m)" in
        x86_64|amd64) printf '%s\n' amd64 ;;
        aarch64|arm64) printf '%s\n' arm64 ;;
        mips*)
            case "$(dd if=/bin/sh bs=1 skip=5 count=1 2>/dev/null)" in
                "$(printf '\001')") printf '%s\n' mipsle ;;
                "$(printf '\002')") printf '%s\n' mips ;;
                *) return 1 ;;
            esac ;;
        *) return 1 ;;
    esac
}

# The locally recorded signed hash is written by the verified pending path.
# Checking it against the exact manifest also fails closed during a pending-state replacement.
vu_dns_pending_candidate() (
    dpc_manifest=$1 dpc_expected=${2:-}
    dpc_arch=$(vu_dns_arch) || exit 1
    dpc_hash=$(vu_signed_hash "$dpc_manifest") || exit 1
    case "$dpc_hash" in ''|*[!0-9a-f]*) exit 1 ;; esac
    [ "${#dpc_hash}" -eq 64 ] && [ "$(vu_pending_get manifest_hash)" = "$dpc_hash" ] || exit 1
    [ -z "$dpc_expected" ] || [ "$dpc_expected" = "$dpc_hash" ] || exit 1
    jq -ce --arg arch "$dpc_arch" --arg hash "$dpc_hash" '
        .signed as $s | select($s.schema == 2) |
        [$s.component_candidates[]? | select(.id == "vward-dns" and .arch == $arch)] |
        select(length == 1) | .[0] |
        {version, arch, manifest_hash:$hash, release:$s.version}
    ' "$dpc_manifest"
)

# Only a verified native architecture may select a signed routing-core asset.
# Test overrides are confined to the existing isolated root fixture boundary.
vu_core_arch() {
    if [ -n "$VU_ROOT_PREFIX" ] && [ -n "${VWARD_TEST_CORE_ARCH:-}" ]; then
        printf '%s\n' "$VWARD_TEST_CORE_ARCH"
    else
        vu_dns_arch
    fi
}

# Reject symlinks, foreign ownership/mode and hard-linked stage leaves. Stop
# before generic backup/install ever follows an unexpected staged path.
vu_core_stage_authority() (
    csa_path=$VU_ROOT_PREFIX$VU_CORE_STAGE_TARGET
    csa_parent=${csa_path%/*}
    while [ "$csa_parent" != "$VU_ROOT_PREFIX/opt" ]; do
        if [ -e "$csa_parent" ] || [ -L "$csa_parent" ]; then
            [ -d "$csa_parent" ] && [ ! -L "$csa_parent" ] && [ -O "$csa_parent" ] &&
                LC_ALL=C ls -ld "$csa_parent" | awk 'NR==1 && substr($1,6,1)!="w" && substr($1,9,1)!="w"{ok=1} END{exit !ok}' || exit 1
        fi
        csa_parent=${csa_parent%/*}
    done
    if [ -e "$csa_path" ] || [ -L "$csa_path" ]; then
        [ -f "$csa_path" ] && [ ! -L "$csa_path" ] && [ -O "$csa_path" ] &&
            LC_ALL=C ls -ld "$csa_path" | awk 'NR==1 && $2==1 && $1~/^-rwxr-xr-x/{ok=1} END{exit !ok}' || exit 1
    fi
)

vu_core_version_check() (
    cvc_file=$1 cvc_arch=$2 cvc_version=$3
    cvc_out=$4
    [ -x "$cvc_file" ] || exit 1
    if [ -n "$VU_ROOT_PREFIX" ] && [ -n "${VWARD_TEST_CORE_EMULATOR:-}" ]; then
        set -- "$VWARD_TEST_CORE_EMULATOR" "$cvc_file" version
    else
        set -- "$cvc_file" version
    fi
    ( ulimit -f 1 && exec timeout -s KILL 5 "$@" ) > "$cvc_out" 2>/dev/null || exit 1
    [ "$(cat "$cvc_out")" = "vward-core $cvc_version linux/$cvc_arch write=selftest,adaptive,list" ]
)

# Called after normal signed archive/per-file validation, before admission or
# runtime writes. Preserve the verified V2 receipt when the full archive uses V1.
vu_core_stage() {
    VU_CORE_STAGE_REQUIRED=0 VU_CORE_STAGE_FETCHED_BYTES=0
    vcs_manifest=$1 vcs_package=$2
    vcs_floor=$(jq -r '.signed.min_updater_version' "$vcs_manifest") || return 1
    vu_version_lt "$vcs_floor" "$VU_CORE_DELIVERY_ENGINE_FLOOR" && return 0
    vu_dns_migration_engine_admit "$vcs_manifest" || return 1
    vcs_receipt=$vcs_manifest
    if [ "$(vu_manifest_schema "$vcs_manifest")" = 1 ]; then
        vcs_receipt=$SELF_DIR/engine-release-manifest.json
    fi
    (vu_manifest_validate_v2 "$vcs_receipt" && vu_manifest_verify_signature "$vcs_receipt") && vu_feed_bound || return 1
    vcs_arch=$(vu_core_arch) || return 1
    case "$vcs_arch" in
        amd64) vu_log INFO "Routing core delivery not required: unsupported core architecture amd64"; return 0 ;;
        arm64|mips|mipsle) ;;
        *) return 1 ;;
    esac
    vcs_row=$(jq -er --arg a "$vcs_arch" '.signed.routing_core[] | select(.arch==$a) | [.version,.gz_sha256,.gz_size,.raw_sha256,.raw_size] | @tsv' "$vcs_receipt") || return 1
    IFS="$(printf '\t')" read -r vcs_version vcs_zip_sha vcs_zip_size vcs_raw_sha vcs_raw_size <<EOF
$vcs_row
EOF
    # Signed V2 file row binds the exact S91 bytes even if a full V1 archive
    # carries them, or the per-file plan omits an unchanged launcher.
    vcs_s91=/opt/etc/init.d/S91vward-route-engine
    vcs_s91_sha=$(jq -er --arg t "$vcs_s91" '.signed.files[] | select(.target==$t and .mode=="0755" and .component=="runtime") | .sha256' "$vcs_receipt") || return 1
    vcs_script=$vcs_package/files$vcs_s91
    [ -f "$vcs_script" ] || vcs_script=$VU_ROOT_PREFIX$vcs_s91
    [ -f "$vcs_script" ] && [ ! -L "$vcs_script" ] && [ -O "$vcs_script" ] &&
        [ "$(sha256sum "$vcs_script" | awk '{print $1}')" = "$vcs_s91_sha" ] || return 1
    [ "$(awk -v a="$vcs_arch" '$1==a")" && $2=="echo" && $4==";;" {print $3}' "$vcs_script")" = "$vcs_raw_sha" ] &&
        [ "$(sed -n 's/^CORE_PIN_VERSION=//p' "$vcs_script")" = "$vcs_version" ] || return 1
    vu_core_stage_authority || return 1
    vcs_free=$(vu_free_kb staging "$VU_STAGING_DIR")
    [ -n "$vcs_free" ] && [ "$vcs_free" -ge $(((vcs_zip_size+vcs_raw_size+1023)/1024+minimum_free_kb)) ] || return 1
    vcs_dir=$(umask 077; mktemp -d "${vcs_package%/*}/core-stage.XXXXXX") || return 1
    vcs_target=$vcs_package/files$VU_CORE_STAGE_TARGET
    # Staging file is private, transport bound to signed content address and
    # compressed size. The existing updater retries via the provider if needed.
    vcs_cached=$VU_ROOT_PREFIX$VU_CORE_STAGE_TARGET
    if [ -f "$vcs_cached" ] && [ ! -L "$vcs_cached" ] &&
        [ "$(wc -c < "$vcs_cached")" = "$vcs_raw_size" ] &&
        [ "$(sha256sum "$vcs_cached" | awk '{print $1}')" = "$vcs_raw_sha" ]; then
        cp "$vcs_cached" "$vcs_dir/raw" || return 1
    else
        if [ -n "$VU_ROOT_PREFIX" ] && [ -n "${VWARD_TEST_FILES_DIR:-}" ]; then
            cp "$VWARD_TEST_FILES_DIR/$vcs_zip_sha" "$vcs_dir/archive" || return 1
        else
            vcs_base=$(jq -r '.signed.files_base' "$vcs_receipt") || return 1
            ( ulimit -f $(((vcs_zip_size+511)/512)) && vu_fetch_bounded "$vcs_base$vcs_zip_sha" "$vcs_dir/archive" "$vcs_zip_size" ) || return 1
        fi
        [ "$(wc -c < "$vcs_dir/archive")" = "$vcs_zip_size" ] &&
            [ "$(sha256sum "$vcs_dir/archive" | awk '{print $1}')" = "$vcs_zip_sha" ] || return 1
        ( ulimit -f $(((vcs_raw_size+511)/512)) && gunzip -c "$vcs_dir/archive" > "$vcs_dir/raw" ) || return 1
        VU_CORE_STAGE_FETCHED_BYTES=$vcs_zip_size
    fi
    [ "$(wc -c < "$vcs_dir/raw")" = "$vcs_raw_size" ] &&
        [ "$(sha256sum "$vcs_dir/raw" | awk '{print $1}')" = "$vcs_raw_sha" ] && chmod 0755 "$vcs_dir/raw" &&
        vu_core_version_check "$vcs_dir/raw" "$vcs_arch" "$vcs_version" "$vcs_dir/version" || return 1
    mkdir -p "${vcs_target%/*}" && mv "$vcs_dir/raw" "$vcs_target" || return 1
    rm -f "$vcs_dir/archive" "$vcs_dir/version"; rmdir "$vcs_dir" || return 1
    for vcs_inventory in "$vcs_package" ${VU_FULL_DIR:+"$VU_FULL_DIR"}; do
        vcs_pm=$vcs_inventory/package-manifest.json
        jq -e --arg t "$VU_CORE_STAGE_TARGET" 'all(.files[];.target!=$t)' "$vcs_pm" >/dev/null || return 1
        jq --arg t "$VU_CORE_STAGE_TARGET" --arg h "$vcs_raw_sha" \
            '.files += [{source:("files"+$t),target:$t,sha256:$h,mode:"0755",component:"runtime",restart_policy:"none",config_policy:"program-only"}]' "$vcs_pm" > "$vcs_pm.new" &&
            mv "$vcs_pm.new" "$vcs_pm" || return 1
    done
    # Derived view for package validation only (never trusted/committed as a
    # signed manifest). The synthetic runtime row came from independent V2.
    vcs_view=${vcs_package%/*}/core-view.json
    jq --slurpfile p "$vcs_package/package-manifest.json" '.signed.affected_components=([$p[0].files[].component]|unique)' "$vcs_manifest" > "$vcs_view" &&
        (vu_package_validate "$vcs_package" "$vcs_view") || return 1
    VU_CORE_STAGE_REQUIRED=1 VU_CORE_STAGE_SHA=$vcs_raw_sha VU_CORE_STAGE_S91_SHA=$vcs_s91_sha
    VU_CORE_STAGE_VERSION=$vcs_version VU_CORE_STAGE_ARCH=$vcs_arch
    if [ -n "${VU_FULL_DIR:-}" ]; then
        VU_CHANGED_FILES=$((VU_CHANGED_FILES+1))
        VU_FETCHED_BYTES=$((VU_FETCHED_BYTES+VU_CORE_STAGE_FETCHED_BYTES))
    fi
    vu_log INFO "Routing core native candidate staged: $vcs_arch $vcs_version (activation pending)"
}

# Verify again beneath the barrier before backup and after installation, not
# while the router is still running its previous inode.
vu_core_stage_prewrite() {
    [ "${VU_CORE_STAGE_REQUIRED:-0}" = 1 ] || return 0
    vu_core_stage_authority || return 1
    vcp_file=$1/files$VU_CORE_STAGE_TARGET
    vcp_s91=$1/files/opt/etc/init.d/S91vward-route-engine
    [ -f "$vcp_s91" ] || vcp_s91=$VU_ROOT_PREFIX/opt/etc/init.d/S91vward-route-engine
    [ -f "$vcp_file" ] && [ ! -L "$vcp_file" ] && [ -f "$vcp_s91" ] && [ ! -L "$vcp_s91" ] &&
        [ "$(sha256sum "$vcp_file" | awk '{print $1}')" = "$VU_CORE_STAGE_SHA" ] &&
        [ "$(sha256sum "$vcp_s91" | awk '{print $1}')" = "$VU_CORE_STAGE_S91_SHA" ]
}

vu_core_stage_readback() {
    [ "${VU_CORE_STAGE_REQUIRED:-0}" = 1 ] || return 0
    vu_core_stage_authority &&
        [ "$(sha256sum "$VU_ROOT_PREFIX$VU_CORE_STAGE_TARGET" | awk '{print $1}')" = "$VU_CORE_STAGE_SHA" ] &&
        [ "$(sha256sum "$VU_ROOT_PREFIX/opt/etc/init.d/S91vward-route-engine" | awk '{print $1}')" = "$VU_CORE_STAGE_S91_SHA" ]
}


# The installed core predates the signed release in common failure cases. Keep
# its exact bytes (not the previous release pin) in the normal backup so a
# later rollback never needs the network to reconstruct them.
vu_core_active_hash() (
    ca_path=$VU_ROOT_PREFIX/opt/share/vward/core/vward-core
    if [ ! -e "$ca_path" ] && [ ! -L "$ca_path" ]; then printf '%s\n' absent; exit 0; fi
    vu_core_stage_authority && [ -f "$ca_path" ] && [ ! -L "$ca_path" ] && [ -O "$ca_path" ] &&
        [ "$(vu_file_mode "$ca_path")" = 755 ] && [ "$(wc -c < "$ca_path")" -le 16777216 ] || exit 1
    sha256sum "$ca_path" | awk '{print $1}'
)

vu_core_backup_active() {
    [ "${VU_CORE_STAGE_REQUIRED:-0}" = 1 ] || return 0
    vcba_dir=$1
    vcba_hash=$(vu_core_active_hash) || return 1
    if [ "$vcba_hash" != absent ]; then
        [ "${#vcba_hash}" = 64 ] && cp -p "$VU_ROOT_PREFIX/opt/share/vward/core/vward-core" "$vcba_dir/core-before" &&
            [ "$(sha256sum "$vcba_dir/core-before" | awk '{print $1}')" = "$vcba_hash" ] &&
            [ "$(vu_core_active_hash)" = "$vcba_hash" ] || return 1
    fi
    printf 'core_before_sha=%s\ncore_candidate_sha=%s\ncore_candidate_s91_sha=%s\n' "$vcba_hash" "$VU_CORE_STAGE_SHA" "$VU_CORE_STAGE_S91_SHA" >> "$vcba_dir/backup.meta"
}

# Verify backup bytes and the managed current inode before restoring. If the
# live PID or disk provenance is ambiguous, HOLD before changing program files.
vu_core_rollback_prepare() {
    vcr_dir=$1
    vcr_old=$(vu_state_get core_before_sha "$vcr_dir/backup.meta" 2>/dev/null || :)
    vcr_new=$(vu_state_get core_candidate_sha "$vcr_dir/backup.meta" 2>/dev/null || :)
    # No special stage row means a historical ordinary backup, unchanged.
    vcr_count=$(awk -F '\t' -v t="$VU_CORE_STAGE_TARGET" '$1==t{n++}END{print n+0}' "$vcr_dir/files.tsv")
    [ "$vcr_count" = 1 ] || { [ "$vcr_count" = 0 ] && [ -z "$vcr_old$vcr_new" ]; return; }
    vu_core_stage_authority || return 1
    case "$vcr_new" in ''|*[!0-9a-f]*) return 1 ;; esac
    [ "${#vcr_new}" = 64 ] || return 1
    if [ "$vcr_old" != absent ]; then
        case "$vcr_old" in ''|*[!0-9a-f]*) return 1 ;; esac
        [ "${#vcr_old}" = 64 ] && [ -f "$vcr_dir/core-before" ] && [ ! -L "$vcr_dir/core-before" ] && [ -O "$vcr_dir/core-before" ] &&
            [ "$(sha256sum "$vcr_dir/core-before" | awk '{print $1}')" = "$vcr_old" ] || return 1
    fi
    vcr_have=$(vu_core_active_hash) || return 1
    [ "$vcr_have" = "$vcr_old" ] && return 0
    [ "$vcr_have" = "$vcr_new" ] || return 1
    # The updater lock/barrier excludes new VWARD writers. A live core is
    # stopped only by the authenticated S91 control entry, with exact inode,
    # PID start and command-line identity. Never kill a guessed process.
    if [ -z "$VU_ROOT_PREFIX" ]; then
        vcr_pidfile=/opt/var/run/vward/core-adaptive.pid
        vcr_pid=$(sed -n '1p' "$vcr_pidfile" 2>/dev/null || :)
        vcr_count=0
        for vcr_exe in /proc/[0-9]*/exe; do
            [ "$vcr_exe" -ef /opt/share/vward/core/vward-core ] || continue
            vcr_count=$((vcr_count+1))
            [ "$vcr_exe" = "/proc/$vcr_pid/exe" ] || return 1
        done
        if [ -n "$vcr_pid" ] && kill -0 "$vcr_pid" 2>/dev/null; then
            [ "$vcr_count" = 1 ] && [ "/proc/$vcr_pid/exe" -ef /opt/share/vward/core/vward-core ] || return 1
        fi
        case "$vcr_count" in
            0) : ;;
            1)
                vcr_launcher_sha=$(vu_state_get core_candidate_s91_sha "$vcr_dir/backup.meta" 2>/dev/null || :)
                [ "${#vcr_launcher_sha}" = 64 ] && [ -O /opt/etc/init.d/S91vward-route-engine ] && [ ! -L /opt/etc/init.d/S91vward-route-engine ] &&
                    [ "$(sha256sum /opt/etc/init.d/S91vward-route-engine | awk '{print $1}')" = "$vcr_launcher_sha" ] &&
                    [ "$(vu_file_mode /opt/etc/init.d/S91vward-route-engine)" = 755 ] &&
                    /opt/etc/init.d/S91vward-route-engine core-rollback-stop "$vcr_new" "$vcr_pid" "$VU_LOCK_TOKEN" || return 1
                VU_RESTART_LIVE=1 ;;
            *) return 1 ;;
        esac
        for vcr_exe in /proc/[0-9]*/exe; do
            [ ! "$vcr_exe" -ef /opt/share/vward/core/vward-core ] || return 1
        done
    fi
    [ "$(vu_core_active_hash)" = "$vcr_new" ] || return 1
    vcr_path=$VU_ROOT_PREFIX/opt/share/vward/core/vward-core
    if [ "$vcr_old" = absent ]; then
        rm -f "$vcr_path.sum" "$vcr_path" || return 1
    else
        vcr_tmp=$(mktemp "${vcr_path%/*}/.core-rollback.XXXXXX") || return 1
        cp -p "$vcr_dir/core-before" "$vcr_tmp" && [ "$(sha256sum "$vcr_tmp" | awk '{print $1}')" = "$vcr_old" ] &&
            rm -f "$vcr_path.sum" && sync && mv -fT "$vcr_tmp" "$vcr_path" || { rm -f "$vcr_tmp"; return 1; }
    fi
    [ "$(vu_core_active_hash)" = "$vcr_old" ] || return 1
    vu_log INFO "Routing core rollback restored exact pre-activation bytes (running status unverified)"
}

# ---------- Files ----------

# vu_v2_fetch LIST DIR: LIST rows "sha256<TAB>size<TAB>destination"; every file
# is fetched in one curl run (one connection) from files_base, or taken from the
# verified cache, and checked against its signed size and sha256.
vu_v2_fetch() {
    list=$1 base=$2
    cache=$VU_PENDING_DIR/files
    config=$list.curl
    : > "$config" || return 1
    while IFS="$(printf '\t')" read -r sha size destination; do
        mkdir -p "$(dirname "$destination")" || return 1
        if [ "$size" = 0 ]; then
            : > "$destination" || return 1
        elif [ "${persist_pending:-1}" = 1 ] && [ -f "$cache/$sha" ] &&
             [ "$(sha256sum "$cache/$sha" | awk '{print $1}')" = "$sha" ]; then
            cp "$cache/$sha" "$destination" || return 1
        elif [ -n "$VU_ROOT_PREFIX" ] && [ -n "${VWARD_TEST_FILES_DIR:-}" ]; then
            [ ! -f "$VWARD_TEST_FILES_DIR/$sha" ] || cp "$VWARD_TEST_FILES_DIR/$sha" "$destination" || return 1
        else
            printf 'url = "%s%s"\noutput = "%s"\n' "$base" "$sha" "$destination" >> "$config" || return 1
        fi
    done < "$list"
    if [ -s "$config" ]; then
        vu_curl --fail --silent --show-error --location --proto '=https' --tlsv1.2 \
            --connect-timeout 15 --max-time 300 --retry 3 --retry-all-errors \
            --max-filesize "$max_package_size" --config "$config" || return 1
    fi
    while IFS="$(printf '\t')" read -r sha size destination; do
        [ -f "$destination" ] || return 1
        [ "$(wc -c < "$destination" | tr -d ' ')" = "$size" ] || return 1
        [ "$(sha256sum "$destination" | awk '{print $1}')" = "$sha" ] || return 1
        if [ "${persist_pending:-1}" = 1 ] && [ ! -f "$cache/$sha" ]; then
            mkdir -p "$cache" && cp "$destination" "$cache/$sha.tmp.$$" && mv -f "$cache/$sha.tmp.$$" "$cache/$sha" || return 1
        fi
    done < "$list"
}

# vu_whole_manifest V2-MANIFEST: the full-package manifest of the same release (the v1 feed, signed
# apart): VU_WHOLE_MANIFEST. Same update id and sequence, schema 1, a valid signature.
vu_whole_manifest() {
    whole_v2=$1
    VU_WHOLE_MANIFEST=$VU_STAGING_DIR/whole-manifest.json
    rm -f "$VU_WHOLE_MANIFEST"
    if [ -n "$VU_ROOT_PREFIX" ] && [ -n "${VWARD_TEST_WHOLE_MANIFEST:-}" ]; then
        [ -r "$VWARD_TEST_WHOLE_MANIFEST" ] || return 1
        cp "$VWARD_TEST_WHOLE_MANIFEST" "$VU_WHOLE_MANIFEST" || return 1
    else
        case "$manifest_url" in https://*/update-manifest.json) ;; *) return 1 ;; esac
        vu_fetch_feed "$manifest_url" "$VU_WHOLE_MANIFEST" "$max_manifest_size" || return 1
    fi
    # Verification uses a shell variable named manifest. Keep the caller's
    # verified schema-2 manifest selected until whole-package staging succeeds.
    (vu_manifest_validate_any "$VU_WHOLE_MANIFEST" && vu_manifest_verify_signature "$VU_WHOLE_MANIFEST") || return 1
    [ "$(vu_manifest_schema "$VU_WHOLE_MANIFEST")" = 1 ] || return 1
    [ "$(jq -r '.signed.update_id' "$VU_WHOLE_MANIFEST")" = "$(jq -r '.signed.update_id' "$whole_v2")" ] &&
        [ "$(jq -r '.signed.sequence' "$VU_WHOLE_MANIFEST")" = "$(jq -r '.signed.sequence' "$whole_v2")" ] || return 1
    if vu_manifest_requires_dns_migration "$whole_v2"; then
        [ "$(jq -r '.signed.min_updater_version' "$VU_WHOLE_MANIFEST")" = "$(jq -r '.signed.min_updater_version' "$whole_v2")" ] &&
        [ "$(jq -r '.signed.version' "$VU_WHOLE_MANIFEST")" = "$(jq -r '.signed.version' "$whole_v2")" ] &&
        [ "$(jq -r '.signed.channel' "$VU_WHOLE_MANIFEST")" = "$(jq -r '.signed.channel' "$whole_v2")" ] || return 1
    fi
}

# vu_method_note METHOD: how the last update came (full or files), for the Panel.
vu_method_note() {
    mkdir -p "$VU_STATE_DIR" 2>/dev/null || return 0
    (umask 077; printf 'last_method=%s\nlast_at=%s\n' "$1" "$(date +%s)" > "$VU_STATE_DIR/method.state.$$") &&
        mv -f "$VU_STATE_DIR/method.state.$$" "$VU_STATE_DIR/method.state" 2>/dev/null || rm -f "$VU_STATE_DIR/method.state.$$"
}

# vu_v2_plan MANIFEST OUT: the signed file rows whose file on the router differs
# (content or mode) or is missing, as "target sha size mode component".  One
# sha256sum and one ls for all files.
vu_v2_plan() {
    manifest=$1 out=$2
    rows=$out.rows
    jq -r '.signed.files[] | [.target, .sha256, (.size | tostring), .mode, .component] | @tsv' "$manifest" > "$rows" || return 1
    while IFS="$(printf '\t')" read -r target sha size mode component; do
        vu_safe_target "$target" || return 1
        ! vu_local_target "$target" || return 1
        [ ! -f "$VU_ROOT_PREFIX$target" ] || printf '%s\n' "$VU_ROOT_PREFIX$target"
    done < "$rows" > "$out.present" || return 1
    : > "$out.sums"; : > "$out.modes"
    if [ -s "$out.present" ]; then
        # Paths are checked above: no blanks, so xargs splits them safely.
        xargs sha256sum < "$out.present" > "$out.sums" || return 1
        xargs ls -ln < "$out.present" > "$out.modes" || return 1
    fi
    awk -F '\t' -v root="$VU_ROOT_PREFIX" '
        FILENAME == ARGV[1] { split($0, f, " "); sum[f[2]] = f[1]; next }
        FILENAME == ARGV[2] {
            n = split($0, g, " "); p = substr(g[1], 2, 9); m = 0
            for (i = 1; i <= 9; i++) {
                c = substr(p, i, 1); b = (i - 1) % 3
                if (c != "-" && c != "S" && c != "T") m += ((b == 0) ? 4 : (b == 1) ? 2 : 1) * (i <= 3 ? 64 : i <= 6 ? 8 : 1)
            }
            mode[g[n]] = sprintf("0%o", m); next
        }
        {
            path = root $1
            if (!(path in sum) || sum[path] != $2 || mode[path] != $4) print
        }' "$out.sums" "$out.modes" "$rows" > "$out" || return 1
}

# vu_v2_stage MANIFEST: a package directory holding only the changed files, in
# the v1 layout, so validation, backup, install, health and rollback stay the
# same code.  Sets VU_PACKAGE_DIR (changed files), VU_FULL_DIR (every signed
# file, for the installed-files record), VU_VIEW_MANIFEST, VU_CHANGED_FILES and
# VU_FETCHED_BYTES.
vu_v2_stage() {
    manifest=$1
    transaction_staging=$VU_STAGING_DIR/transaction.$$
    package_dir=$transaction_staging/package
    full_dir=$transaction_staging/full
    mkdir -p "$package_dir" "$full_dir" || return 1
    changed=$transaction_staging/changed.tsv
    vu_v2_plan "$manifest" "$changed" || return 1

    VU_CHANGED_FILES=$(grep -c . "$changed")
    VU_FETCHED_BYTES=$(awk -F '\t' '{sum += $3} END {printf "%.0f\n", sum}' "$changed")
    [ "$VU_FETCHED_BYTES" -le "$max_unpacked_size" ] || return 1
    staging_free=$(vu_free_kb staging "$VU_STAGING_DIR")
    [ -n "$staging_free" ] && [ "$staging_free" -ge $(((VU_FETCHED_BYTES + 1023) / 1024 + minimum_free_kb)) ] || return 1

    base=$(jq -r '.signed.files_base' "$manifest")
    awk -F '\t' -v dir="$package_dir/files" '{print $2 "\t" $3 "\t" dir $1}' "$changed" > "$transaction_staging/fetch.tsv" || return 1
    vu_v2_fetch "$transaction_staging/fetch.tsv" "$base" || return 1

    jq -R -s 'split("\n") | map(select(length > 0) | split("\t")
        | {source: ("files" + .[0]), target: .[0], sha256: .[1], mode: .[3], component: .[4],
           restart_policy: "none", config_policy: "program-only"}) | {schema: 1, files: .}' \
        "$changed" > "$package_dir/package-manifest.json" || return 1
    jq '{schema: 1, files: [.signed.files[] | {source: ("files" + .target), target, sha256, mode, component,
           restart_policy: "none", config_policy: "program-only"}]}' "$manifest" > "$full_dir/package-manifest.json" || return 1
    # The signed manifest with the components this run really changes: what the
    # v1 package checks compare the package with.
    VU_VIEW_MANIFEST=$transaction_staging/view.json
    jq --slurpfile p "$package_dir/package-manifest.json" \
        '.signed.affected_components = ([$p[0].files[].component] | unique)' "$manifest" > "$VU_VIEW_MANIFEST" || return 1
    if [ "$VU_CHANGED_FILES" -gt 0 ]; then
        (vu_package_validate "$package_dir" "$VU_VIEW_MANIFEST") || return 1
    fi
    VU_PACKAGE_DIR=$package_dir
    VU_FULL_DIR=$full_dir
}

# vu_note SEV TITLE [TEXT]: the bell's history in the Panel (the line vward_note writes; the
# engine keeps its own copy: it runs from its slot, without the runtime library).
vu_note() {
    vn_d=${VWARD_CONSOLE_NOTES:-$VU_ROOT_PREFIX/opt/var/lib/vward/console} vn_now=$(date +%s)
    (umask 077; mkdir -p "$vn_d" && printf '%s-%s\t%s\t%s\t\tu-vward\t%s\t%s\n' "$vn_now" "$$" "$vn_now" "$1" \
        "$(printf '%s' "$2" | tr '\000-\037\177' ' ')" "$(printf '%s' "${3:-}" | tr '\000-\037\177' ' ')" >> "$vn_d/notes.tsv") 2>/dev/null || return 0
    [ "$(wc -l < "$vn_d/notes.tsv")" -le 220 ] ||
        { tail -n 200 "$vn_d/notes.tsv" > "$vn_d/notes.tsv.$$" && mv -f "$vn_d/notes.tsv.$$" "$vn_d/notes.tsv"; } 2>/dev/null || rm -f "$vn_d/notes.tsv.$$"
    return 0
}

vu_last_apply_write() {
    mkdir -p "$VU_STATE_DIR" || return 1
    {
        printf 'version=%s\n' "$1"
        printf 'schema=%s\n' "$2"
        printf 'changed_files=%s\n' "$3"
        printf 'fetched_bytes=%s\n' "$4"
        printf 'engine_version=%s\n' "$VU_ENGINE_VERSION"
        printf 'applied_at=%s\n' "$(date -u '+%Y-%m-%dT%H:%M:%SZ')"
    } > "$VU_STATE_DIR/last-apply.state.tmp.$$" && mv -f "$VU_STATE_DIR/last-apply.state.tmp.$$" "$VU_STATE_DIR/last-apply.state"
}

# ---------- Engine slots ----------

vu_updater_root() { printf '%s\n' "${VWARD_UPDATER_ROOT:-$VU_ROOT_PREFIX/opt/share/vward/updater}"; }

# The slot the current engine runs from, and the other one.
vu_engine_slots() {
    slots_root=$(vu_updater_root)
    VU_ACTIVE_SLOT=$(CDPATH= cd -- "$slots_root/current" 2>/dev/null && pwd -P) || return 1
    case "$VU_ACTIVE_SLOT" in
        */slots/A) VU_NEXT_SLOT=${VU_ACTIVE_SLOT%/A}/B ;;
        */slots/B) VU_NEXT_SLOT=${VU_ACTIVE_SLOT%/B}/A ;;
        *) return 1 ;;
    esac
}

vu_engine_newer() {
    manifest_engine=$(jq -r '.signed.engine.version // empty' "$1" 2>/dev/null)
    [ -n "$manifest_engine" ] && vu_version_lt "$VU_ENGINE_VERSION" "$manifest_engine"
}

# vu_engine_outdated MANIFEST: a newer signed engine, or the same version with
# other files - the component registry travels with the engine and names the
# owner of every program file, so a release that adds a file changes it.
vu_engine_outdated() {
    vu_engine_newer "$1" && return 0
    manifest_engine=$(jq -r '.signed.engine.version // empty' "$1" 2>/dev/null)
    [ "$manifest_engine" = "$VU_ENGINE_VERSION" ] || return 1
    ! vu_engine_check_dir "$SELF_DIR" "$1" 2>/dev/null
}

# Construct the new symlink beside current, flush the fully prepared slot,
# then replace the name with a single rename. -T prevents mv following the
# destination symlink into its directory. No unlink+symlink fallback on a
# BusyBox which lacks -T: old current must remain intact.
vu_engine_switch_slot() (
    ess_root=$(CDPATH= cd -- "$(vu_updater_root)" 2>/dev/null && pwd -P) || exit 1
    ess_to=$1
    [ -L "$ess_root/current" ] && [ -d "$ess_to" ] || exit 1
    case "$ess_to" in "$ess_root/slots/A"|"$ess_root/slots/B") ;; *) exit 1 ;; esac
    ess_tmp=$ess_root/.current.next.$$
    [ ! -e "$ess_tmp" ] && [ ! -L "$ess_tmp" ] || exit 1
    ln -s "$ess_to" "$ess_tmp" || exit 1
    sync && mv -fT "$ess_tmp" "$ess_root/current" || { rm -f "$ess_tmp"; exit 1; }
    [ "$(CDPATH= cd -- "$ess_root/current" 2>/dev/null && pwd -P)" = "$ess_to" ] || exit 1
    sync
)

# vu_engine_install_from DIR MANIFEST: DIR holds the engine files of MANIFEST,
# already checked.  Syntax, a self-test of the new engine against the same signed
# manifest, then the inactive slot and an atomic switch of "current".
vu_engine_install_from() {
    dir=$1 manifest=$2
    vu_engine_slots || return 1
    want=$(jq -r '.signed.engine.version' "$manifest")
    jq -r '.signed.engine.files[] | [.name, .mode] | @tsv' "$manifest" |
    while IFS="$(printf '\t')" read -r name mode; do
        chmod "$mode" "$dir/$name" || exit 1
        case "$name" in *.sh) sh -n "$dir/$name" || exit 1 ;; esac
    done || return 1
    got=$(VWARD_ENGINE_SELF_TEST=1 sh "$dir/vward-update.sh" --self-test "$manifest" 2>/dev/null | sed -n 's/^engine_version=//p')
    [ "$got" = "$want" ] || { vu_log ERROR "New engine failed its self-test (reports '${got:-nothing}', expected $want)"; return 1; }
    # The same engine whose programs are unchanged (a release carries a new component registry):
    # the data files are replaced in the running slot, one by one and atomically, and the
    # engine stays where it is (fix.30 logged «2.0.9 -> 2.0.9» and swapped the slot).
    if [ "$want" = "$VU_ENGINE_VERSION" ] && jq -r '.signed.engine.files[].name' "$manifest" | {
        same=0
        while IFS= read -r name; do
            case "$name" in *.sh) cmp -s "$dir/$name" "$VU_ACTIVE_SLOT/$name" || exit 1; same=1 ;; esac
        done
        [ "$same" = 1 ]
    }; then
        jq -r '.signed.engine.files[].name' "$manifest" | while IFS= read -r name; do
            case "$name" in *.sh) continue ;; esac
            cmp -s "$dir/$name" "$VU_ACTIVE_SLOT/$name" && continue
            cp -p "$dir/$name" "$VU_ACTIVE_SLOT/.$name.new.$$" && mv -f "$VU_ACTIVE_SLOT/.$name.new.$$" "$VU_ACTIVE_SLOT/$name" || exit 1
        done || { rm -f "$VU_ACTIVE_SLOT"/.*.new.$$; return 1; }
        vu_engine_store_receipt "$VU_ACTIVE_SLOT" "$manifest" || return 1
        vu_log INFO "Update engine $want: data files refreshed (slot ${VU_ACTIVE_SLOT##*/})"
        return 0
    fi
    next_new=$VU_NEXT_SLOT.new.$$
    rm -rf "${next_new:?}"
    mkdir -p "$next_new" || return 1
    jq -r '.signed.engine.files[].name' "$manifest" | while IFS= read -r name; do
        cp -p "$dir/$name" "$next_new/$name" || exit 1
    done || { rm -rf "${next_new:?}"; return 1; }
    vu_engine_store_receipt "$next_new" "$manifest" || { rm -rf "${next_new:?}"; return 1; }
    rm -rf "${VU_NEXT_SLOT:?}" && mv "$next_new" "$VU_NEXT_SLOT" || return 1
    vu_journal_set engine_previous_slot "$VU_ACTIVE_SLOT" || return 1
    # Verified inactive slot is durable. If the machine stops here, only
    # this signed sequence/id (or newer) may resume the engine handoff.
    if [ "${bridge_commit_trust:-0}" = 1 ]; then
        vu_trust_check_and_maybe_advance "$manifest" 1 || return 1
    fi
    vu_engine_switch_slot "$VU_NEXT_SLOT" || return 1
    vu_journal_set engine_version "$want" || :
    vu_log INFO "Update engine $VU_ENGINE_VERSION -> $want (slot ${VU_NEXT_SLOT##*/})"
}

# Higher floor: bounded, verified files only, no writes to the product or its
# pending cache. Distinguish an unavailable transport from bytes that do not
# match; neither outcome admits the product to the old engine.
vu_bridge_files() (
    bf_list=$1 bf_base=$2
    while IFS="$(printf '\t')" read -r bf_sha bf_size bf_dst; do
        if [ -n "$VU_ROOT_PREFIX" ] && [ -n "${VWARD_TEST_FILES_DIR:-}" ]; then
            cp "$VWARD_TEST_FILES_DIR/$bf_sha" "$bf_dst" || exit "$VU_NETWORK_ERROR"
        else
            ( ulimit -f "$(((bf_size+511)/512))" &&
              vu_fetch_bounded "$bf_base$bf_sha" "$bf_dst" "$bf_size" ) || exit "$VU_NETWORK_ERROR"
        fi
        [ -f "$bf_dst" ] && [ ! -L "$bf_dst" ] &&
            [ "$(wc -c < "$bf_dst" | tr -d ' ')" = "$bf_size" ] &&
            [ "$(sha256sum "$bf_dst" | awk '{print $1}')" = "$bf_sha" ] ||
            exit "$VU_VERIFY_ERROR"
    done < "$bf_list"
)

# vu_engine_update MANIFEST: fetch the engine files a newer signed engine has and
# install them.  Only the files that differ from the running engine are fetched.
vu_engine_update() {
    manifest=$1
    stage=$VU_STAGING_DIR/engine.$$
    rm -rf "${stage:?}"
    mkdir -p "$stage" || return 1
    base=$(jq -r '.signed.files_base' "$manifest")
    : > "$stage.fetch" || return 1
    jq -r '.signed.engine.files[] | [.name, .sha256, (.size | tostring)] | @tsv' "$manifest" |
    while IFS="$(printf '\t')" read -r name sha size; do
        if [ -f "$SELF_DIR/$name" ] && [ "$(sha256sum "$SELF_DIR/$name" | awk '{print $1}')" = "$sha" ]; then
            cp "$SELF_DIR/$name" "$stage/$name" || exit 1
        else
            printf '%s\t%s\t%s\n' "$sha" "$size" "$stage/$name" >> "$stage.fetch" || exit 1
        fi
    done || { rm -rf "${stage:?}" "$stage.fetch"; return 1; }
    if [ "${2:-}" = prerequisite ]; then
        vu_bridge_files "$stage.fetch" "$base"
    else
        vu_v2_fetch "$stage.fetch" "$base"
    fi
    ef_rc=$?
    [ "$ef_rc" = 0 ] || { rm -rf "${stage:?}" "$stage.fetch" "$stage.fetch.curl"; return "$ef_rc"; }
    rm -f "$stage.fetch" "$stage.fetch.curl"
    if ! vu_feed_bound; then rm -rf "${stage:?}"; return 1; fi
    vu_engine_install_from "$stage" "$manifest"
    rc=$?
    rm -rf "${stage:?}"
    return "$rc"
}

# vu_engine_check_dir DIR MANIFEST: every engine file of MANIFEST in DIR, as signed.
vu_engine_check_dir() {
    jq -r '.signed.engine.files[] | [.name, .sha256, (.size | tostring)] | @tsv' "$2" |
    while IFS="$(printf '\t')" read -r name sha size; do
        [ -f "$1/$name" ] && [ ! -L "$1/$name" ] || exit 1
        [ "$(wc -c < "$1/$name" | tr -d ' ')" = "$size" ] || exit 1
        [ "$(sha256sum "$1/$name" | awk '{print $1}')" = "$sha" ] || exit 1
    done
}

# A receipt is the original signed schema-2 manifest, never a self-asserted
# version string. Stage it in the inactive slot before changing current.
vu_engine_store_receipt() (
    er_dir=$1 er_manifest=$2
    vu_engine_check_dir "$er_dir" "$er_manifest" || exit 1
    er_tmp=$er_dir/.engine-receipt.$$
    (umask 077; cp "$er_manifest" "$er_tmp" && chmod 0600 "$er_tmp") &&
        mv -f "$er_tmp" "$er_dir/engine-release-manifest.json" || { rm -f "$er_tmp"; exit 1; }
    sync
)

vu_engine_inventory_complete() {
    jq -e '(.signed.engine.files | map(.name) | sort) == ["component-registry.json","vward-update-bootstrap.sh","vward-update-common-base.sh","vward-update-common.sh","vward-update-delta.sh","vward-update-hardening.sh","vward-update-health.sh","vward-update-rollback.sh","vward-update-watch.sh","vward-update.sh"]' "$1" >/dev/null
}

vu_manifest_requires_dns_migration() {
    dm_required=$(jq -r '.signed.min_updater_version' "$1") || return 1
    vu_semver_valid "$dm_required" && ! vu_version_lt "$dm_required" "$VU_DNS_MIGRATION_ENGINE_FLOOR"
}

# Validate the actual active physical slot, all signed engine files, and the
# same release's signed v2 receipt if installing its schema-1 archive.
vu_dns_migration_engine_admit() (
    dm_manifest=$1
    vu_engine_slots || exit 1
    [ "$(CDPATH= cd -- "$SELF_DIR" 2>/dev/null && pwd -P)" = "$VU_ACTIVE_SLOT" ] || exit 1
    dm_schema=$(vu_manifest_schema "$dm_manifest")
    if [ "$dm_schema" = 2 ]; then
        dm_engine_manifest=$dm_manifest
    elif [ "$dm_schema" = 1 ]; then
        dm_engine_manifest=$VU_ACTIVE_SLOT/engine-release-manifest.json
        [ -f "$dm_engine_manifest" ] && [ ! -L "$dm_engine_manifest" ] && [ -O "$dm_engine_manifest" ] &&
            [ "$(wc -c < "$dm_engine_manifest" | tr -d ' ')" -le "$max_manifest_size" ] || exit 1
        vu_manifest_validate_v2 "$dm_engine_manifest" && vu_manifest_verify_signature "$dm_engine_manifest" || exit 1
        for field in update_id sequence version channel min_updater_version; do
            [ "$(jq -r ".signed.$field" "$dm_manifest")" = "$(jq -r ".signed.$field" "$dm_engine_manifest")" ] || exit 1
        done
    else exit 1; fi
    vu_engine_inventory_complete "$dm_engine_manifest" || exit 1
    [ "$(jq -r '.signed.engine.version' "$dm_engine_manifest")" = "$VU_ENGINE_VERSION" ] || exit 1
    ! vu_version_lt "$VU_ENGINE_VERSION" "$VU_DNS_MIGRATION_ENGINE_FLOOR" || exit 1
    vu_engine_check_dir "$VU_ACTIVE_SLOT" "$dm_engine_manifest" || exit 1
    # Adoption sets the signed modes. Check these independently at execution.
    jq -r '.signed.engine.files[] | [.name,.mode] | @tsv' "$dm_engine_manifest" | while IFS="$(printf '\t')" read -r n m; do
        [ "$(vu_file_mode "$VU_ACTIVE_SLOT/$n")" = "${m#0}" ] || exit 1
    done || exit 1
    [ "$dm_schema" != 2 ] || vu_engine_store_receipt "$VU_ACTIVE_SLOT" "$dm_engine_manifest"
)

# The unsafe 2.0.14 engine may still be a legitimate pre-migration slot;
# prevent crossing the floor only once preservation is required/committed.
# A signed low-floor historic receipt alone is not a migration commitment.
vu_dns_migration_revert_floor_active() (
    vu_version_lt "$VU_ENGINE_VERSION" "$VU_DNS_MIGRATION_ENGINE_FLOOR" && exit 1
    rf_legacy=${VWARD_DNS_PILOT_STATE:-$VU_ROOT_PREFIX/opt/var/lib/vward/dns-pilot}/auto
    for rf_file in "$rf_legacy/media-owned" "$rf_legacy/media-enabled"; do
        [ ! -e "$rf_file" ] && [ ! -L "$rf_file" ] || exit 0
    done
    rf_version=$(vu_installed_version) || exit 0
    vu_semver_valid "$rf_version" || exit 0
    ! vu_version_lt "$rf_version" '0.2.0-rc.2.fix.40' && exit 0
    rf_receipt=$VU_ACTIVE_SLOT/engine-release-manifest.json
    [ -e "$rf_receipt" ] || [ -L "$rf_receipt" ] || exit 1
    [ -f "$rf_receipt" ] && [ ! -L "$rf_receipt" ] && [ -O "$rf_receipt" ] &&
        vu_manifest_validate_v2 "$rf_receipt" && vu_manifest_verify_signature "$rf_receipt" || exit 0
    vu_manifest_requires_dns_migration "$rf_receipt"
)

vu_dns_migration_revert_receipt() (
    rr_dir=$1 rr_version=$2 rr_receipt=$1/engine-release-manifest.json
    [ -f "$rr_receipt" ] && [ ! -L "$rr_receipt" ] && [ -O "$rr_receipt" ] &&
        [ "$(wc -c < "$rr_receipt" | tr -d ' ')" -le "$max_manifest_size" ] || exit 1
    vu_manifest_validate_v2 "$rr_receipt" && vu_manifest_verify_signature "$rr_receipt" || exit 1
    [ "$(jq -r '.signed.engine.version' "$rr_receipt")" = "$rr_version" ] &&
        [ "$(jq -r '.signed.channel' "$rr_receipt")" = "$channel" ] &&
        vu_engine_check_dir "$rr_dir" "$rr_receipt" || exit 1
    jq -r '.signed.engine.files[] | [.name,.mode] | @tsv' "$rr_receipt" | while IFS="$(printf '\t')" read -r n m; do
        [ "$(vu_file_mode "$rr_dir/$n")" = "${m#0}" ] || exit 1
    done
)
