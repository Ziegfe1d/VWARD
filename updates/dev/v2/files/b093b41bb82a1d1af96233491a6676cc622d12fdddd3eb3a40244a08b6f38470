#!/bin/sh
# Explicit local recovery only. Run using firmware /bin/sh, never /opt/bin/sh.
# No download, no automatic upgrade, no edit of the opkg database.
PATH=/bin:/sbin:/usr/bin:/usr/sbin; export PATH
umask 077
set -u
R=${VWARD_ROOT_PREFIX:-}; O=$R/opt
DB=$O/lib/opkg/status; OPKG=$O/bin/opkg; BB=$O/bin/busybox
S=$O/var/lib/vward/entware; E=$O/var/lib/vward/ext-update
P=$S/busybox.pending; B=$S/busybox-recovery
fail() { printf '%s\n' "busybox_recovery=$1" >&2; exit 75; }
[ "$#" = 2 ] && [ "$2" = BUSYBOX_RECOVERY ] || fail confirmation_required
case $1 in apply|restore) ;; *) fail invalid_action ;; esac
# The running shell and required tools must be available independently of Entware.
real_opt=$(readlink -f "$O") || fail opt_unavailable
case $(readlink -f /proc/$$/exe 2>/dev/null) in /opt/*|"$O"/*|"$real_opt"/*|'') fail firmware_shell_required ;; esac
for tool in awk sha256sum tar timeout sync cp mv rm mkdir rmdir readlink sort wc grep head sed ln cat df ps tr cmp; do
    loc=$(command -v "$tool") || fail firmware_tool_missing
    case $(readlink -f "$loc") in /opt/*|"$O"/*|"$real_opt"/*|'') fail firmware_tool_missing ;; esac
done
[ -r "$O/lib/vward/vward-runtime-admission.sh" ] || fail lock_unavailable
. "$O/lib/vward/vward-runtime-admission.sh"
mkdir -p "$S" "$E" || fail state_unavailable
[ -d "$S" ] && [ ! -L "$S" ] && [ -O "$S" ] && [ -d "$E" ] && [ ! -L "$E" ] && [ -O "$E" ] || fail state_unavailable
vward_lock_take "$E/lock" || fail ext_update_busy
lock=0
cleanup() { [ "$lock" = 0 ] || vward_lock_release "$S/.lock" >/dev/null 2>&1 || :; vward_lock_release "$E/lock" >/dev/null 2>&1 || :; }
trap cleanup EXIT
vward_lock_take "$S/.lock" || fail entware_busy
lock=1
# A child opkg may outlive its VWARD supervisor (SIGKILL). Never recover
# concurrently, even if the VWARD lock's original process is gone.
opkg_idle() {
    opkg_path=$(readlink -f "$OPKG") || return 1
    for proc in /proc/[0-9]*; do
        [ -d "$proc" ] || continue
        exe=$(readlink -f "$proc/exe" 2>/dev/null) || continue
        [ "$exe" != "$opkg_path" ] || return 1
        # A shell stand-in or interpreter also retains the absolute argv path.
        tr '\000' '\n' < "$proc/cmdline" 2>/dev/null | grep -Fxq "$OPKG" && return 1
    done
    return 0
}
[ -x "$OPKG" ] && opkg_idle || fail package_manager_busy
# Exact single BusyBox stanza, including architecture and held status.
row() { awk '/^Package: / {on=($2=="busybox");if(on)n++} /^$/ {on=0} on&&/^Version: / {v=$2;nv++} on&&/^Architecture: / {a=$2;na++} on&&/^Status: / {s=$2" "$3" "$4;ns++} END{if(n==1&&nv==1&&na==1&&ns==1)print v,a,s;else exit 1}' "$DB"; }
hash() { sha256sum "$1" | awk 'NR==1 {print $1}'; }
# opkg_install_cmd at 80503d94 calls opkg_configure_packages(NULL), even
# when only one archive was named. No other unpacked or incomplete package
# may enter this transaction; compare all unrelated package states afterwards.
other_states() {
    awk '
      function finish() {
          if (p=="" || p=="busybox") return
          if (ns!=1 || nv>1 || na>1 || (status!="installed" && status!="not-installed" && status!="config-files")) {bad=1;return}
          if (status=="installed" && v=="") {bad=1;return}
          if (seen[p]++) {bad=1;return}
          print p "|" v "|" a "|" want "|" flag "|" status
      }
      /^Package: / {finish(); p=$2; v=a=want=flag=status="";ns=nv=na=0;next}
      /^Version: / {v=$2;nv++}
      /^Architecture: / {a=$2;na++}
      /^Status: / {want=$2;flag=$3;status=$4;ns++;if(NF!=4)bad=1}
      END {finish();exit bad}
    ' "$DB"
}

valid_name() { case $1 in ''|.|..|*/*) return 1;; esac; printf '%s\n' "$1" | grep -Eq '^([A-Za-z0-9_.+-]+|\[|\[\[)$'; }
normalize_keep() {
    keep=$O/bin/.busybox.opkg-keep
    [ -e "$keep" ] || [ -L "$keep" ] || return 0
    [ -f "$keep" ] && [ ! -L "$keep" ] && [ "$(hash "$keep")" = "$(cat "$B/binary.sha")" ] || return 1
    while IFS='|' read -r path target; do
        [ -L "$O/$path" ] && [ "$(readlink -f "$O/$path")" = "$(readlink -f "$keep")" ] || continue
        [ "$target" != '-' ] || return 1
        ln -snf "$target" "$O/$path" || return 1
    done < "$B/links"
    for link in "$O"/bin/* "$O"/sbin/*; do
        [ -L "$link" ] && [ "$(readlink -f "$link")" = "$(readlink -f "$keep")" ] && return 1
    done
    rm -f "$keep"
}
# Only restore the binary/payload and actual applet links, never status or info/*.list.
restore_files() {
    # Validate all slots before changing even one file. Refuse a new unrelated
    # link/regular file instead of overwriting it after an interrupted operation.
    while IFS='|' read -r path target; do
        case $path in bin/*|sbin/*) ;; *) return 1 ;; esac
        valid_name "${path#*/}" || return 1
        if [ -L "$O/$path" ]; then
            old=$(readlink "$O/$path") || return 1
            case $old in "$target"|busybox|/opt/bin/busybox|../bin/busybox|/opt/bin/.busybox.opkg-keep|.busybox.opkg-keep) ;; *) return 1 ;; esac
        elif [ -e "$O/$path" ]; then return 1; fi
    done < "$B/links"
    [ -s "$B/binary.sha" ] && [ "$(hash "$B/busybox")" = "$(cat "$B/binary.sha")" ] || return 1
    cp -p "$B/busybox" "$BB.vward-recovery.$$" && mv -f "$BB.vward-recovery.$$" "$BB" || return 1
    cp -p "$B/applets" "$O/share/busybox_applets.lst.dist.vward-recovery.$$" && mv -f "$O/share/busybox_applets.lst.dist.vward-recovery.$$" "$O/share/busybox_applets.lst.dist" || return 1
    while IFS='|' read -r path target; do
        case $path in bin/*|sbin/*) ;; *) return 1 ;; esac
        # No overwrite of a competing regular file; restore only known applet slots.
        valid_name "${path#*/}" || return 1
        [ ! -e "$O/$path" ] || [ -L "$O/$path" ] || return 1
        if [ "$target" = '-' ]; then
            [ ! -L "$O/$path" ] || rm -f "$O/$path" || return 1
        else
            ln -snf "$target" "$O/$path" || return 1
        fi
    done < "$B/links"
    # Current Entware 1.38 prerm may leave .busybox.opkg-keep and redirect
    # links there. Restore the known original slots, then remove ONLY the
    # verified transaction-created keep binary if no remaining links need it.
    normalize_keep || return 1
    sync
    [ "$(timeout 3 "$BB" sh -c 'printf "%s\n" SHELL_OK')" = SHELL_OK ] || return 1
}
if [ "$1" = restore ]; then
    [ -f "$P" ] && [ ! -L "$P" ] && [ -d "$B" ] && [ ! -L "$B" ] && [ -O "$B" ] || fail nothing_to_restore
    # Explicit recovery after a stopped/interrupted transaction. A pending state
    # remains and ordinary VWARD package operations stay blocked until resolved.
    restore_files || fail restore_failed
    "$OPKG" flag hold busybox >/dev/null 2>&1 || fail hold_unverified
    fail package_state_requires_review
fi
[ ! -e "$P" ] && [ ! -L "$P" ] && [ ! -e "$B" ] || fail unresolved_recovery
for f in "$S"/*.pending "$S"/*.unknown; do [ ! -e "$f" ] && [ ! -L "$f" ] || fail entware_unresolved; done
[ -f "$DB" ] && [ ! -L "$DB" ] && [ -x "$OPKG" ] && [ ! -L "$OPKG" ] && [ -x "$BB" ] && [ ! -L "$BB" ] || fail package_state_unavailable
st=$(row) || fail package_state_unverified
set -- $st
[ "$#" = 5 ] && [ "$1" = 1.38.0-5 ] && [ "$3 $4 $5" = 'install hold installed' ] || fail unexpected_package_state
A=$2
case "$A" in
 mipsel-3.4) want=9153db51d5bc8f6a9ee8e32d7072a588c7e794abc4c80e9214a6f666c4028289; size=353409 ;;
 mips-3.4) want=2666501f7428bdafa0e3d1192d4f61ef7dbeca682c4f13bf8ef081fa9e14b79b; size=351812 ;;
 *) fail unsupported_architecture ;;
esac
awk -v a="$A" '$1=="arch"&&$2==a {n++} END{exit n!=1}' "$O/etc/opkg.conf" || fail architecture_unverified
pkg=$O/var/cache/vward/entware/busybox_1.37.0-6_$A.ipk
[ -f "$pkg" ] && [ ! -L "$pkg" ] && [ "$(wc -c < "$pkg" | tr -d '[:space:]')" = "$size" ] && [ "$(hash "$pkg")" = "$want" ] || fail archive_unverified
# Private journal on the same persistent filesystem. No mutation before all checks pass.
[ "$(df -Pk "$O" | awk 'NR==2 {print $4}')" -ge 20480 ] || fail insufficient_space
[ ! -e "$O/bin/.busybox.opkg-keep" ] && [ ! -L "$O/bin/.busybox.opkg-keep" ] || fail prior_transaction_unresolved
mkdir "$B" || fail state_unavailable
trap 'if [ ! -e "$P" ] && [ ! -e "$B/result" ]; then rm -rf "$B"; fi; cleanup' EXIT
other_states > "$B/other.raw" && sort "$B/other.raw" > "$B/other.before" || fail unrelated_package_incomplete
cp -p "$pkg" "$B/package.ipk" && [ "$(hash "$B/package.ipk")" = "$want" ] || fail archive_changed
pkg=$B/package.ipk
tar -xzOf "$pkg" ./control.tar.gz > "$B/control.tgz" && tar -xzOf "$B/control.tgz" ./control > "$B/control" && tar -xzOf "$pkg" ./data.tar.gz > "$B/data.tgz" || fail invalid_archive
[ "$(sed -n 's/^Package: //p' "$B/control")" = busybox ] && [ "$(sed -n 's/^Version: //p' "$B/control")" = 1.37.0-6 ] && [ "$(sed -n 's/^Architecture: //p' "$B/control")" = "$A" ] || fail invalid_archive_metadata
awk '/^Package: / {on=($2=="busybox-selinux")} on&&/^Status: /&&$4=="installed"{bad++} END{exit bad!=0}' "$DB" || fail incompatible_package
for dep in libc libssp librt libpthread; do awk -v p="$dep" '/^Package: /{on=($2==p);if(on)n++} /^$/{on=0} on&&/^Status: /&&$4=="installed"{ok++} END{exit n!=1||ok!=1}' "$DB" || fail dependency_unverified; done
# Only reconcile database for the exact working binary previously rolled back.
tar -xzOf "$B/data.tgz" ./opt/bin/busybox > "$B/target" && [ "$(hash "$BB")" = "$(hash "$B/target")" ] || fail running_binary_not_matching_archive
[ "$(timeout 3 "$BB" --help 2>/dev/null | head -n1 | awk '{print $1,$2}')" = 'BusyBox v1.37.0' ] && [ "$(timeout 3 "$BB" sh -c 'echo SHELL_OK')" = SHELL_OK ] && [ "$(readlink -f "$O/bin/sh")" = "$(readlink -f "$BB")" ] || fail working_shell_unverified
[ -f "$O/share/busybox_applets.lst.dist" ] && [ ! -L "$O/share/busybox_applets.lst.dist" ] || fail applet_inventory_unverified
cp -p "$BB" "$B/busybox" && hash "$B/busybox" > "$B/binary.sha" && cp -p "$O/share/busybox_applets.lst.dist" "$B/applets" || fail backup_failed
tar -xzOf "$B/data.tgz" ./opt/share/busybox_applets.lst.dist > "$B/target-applets" || fail invalid_archive
# Snapshot only links resolving to BusyBox and prospective applet slots which are absent.
{ cat "$B/target-applets"; printf '%s\n' 'bin/[' 'bin/basename' bin/sh; for f in "$O"/bin/* "$O"/sbin/*; do [ -L "$f" ] && [ "$(readlink -f "$f")" = "$(readlink -f "$BB")" ] && printf '%s\n' "${f#"$O"/}"; done; } | sort -u > "$B/slots"
: > "$B/links"
while IFS= read -r path; do
    case $path in bin/*|sbin/*) ;; *) fail invalid_applet ;; esac
    valid_name "${path#*/}" || fail invalid_applet
    if [ -L "$O/$path" ]; then
        [ "$(readlink -f "$O/$path")" = "$(readlink -f "$BB")" ] || fail competing_applet_link
        target=$(readlink "$O/$path") || fail backup_failed
        case $target in busybox|/opt/bin/busybox|../bin/busybox) ;; *) fail unsupported_applet_link ;; esac
    elif [ -e "$O/$path" ]; then
        case $path in bin/'['|bin/basename|bin/sh) fail competing_applet_file ;; esac
        continue
    else target=-; fi
    printf '%s|%s\n' "$path" "$target" >> "$B/links" || fail backup_failed
done < "$B/slots"
other_states > "$B/other.raw" && sort "$B/other.raw" > "$B/other.next" && cmp -s "$B/other.before" "$B/other.next" || fail unrelated_package_changed
[ "$(row)" = "$st" ] || fail stale_package_state
# `--nodeps` prevents fetching dependencies; they were checked independently above.
# A local immutable archive only; never `opkg update` or global `upgrade`.
"$OPKG" --noaction --nodeps --force-downgrade install "$pkg" > "$B/plan" 2>&1 || fail package_plan_unverified
[ "$(row)" = "$st" ] && [ "$(hash "$pkg")" = "$want" ] && [ "$(hash "$BB")" = "$(cat "$B/binary.sha")" ] && opkg_idle || fail stale_package_state
other_states > "$B/other.raw" && sort "$B/other.raw" > "$B/other.next" && cmp -s "$B/other.before" "$B/other.next" || fail unrelated_package_changed
printf '%s\n' "$st" > "$P" && sync || fail journal_failed
# After journal commit, failed package operation can only recover executable/links;
# never claim that opkg database was rolled back or permit an automatic retry.
if "$OPKG" --nodeps --force-downgrade install "$pkg" > "$B/opkg.log" 2>&1 &&
   "$OPKG" flag hold busybox >> "$B/opkg.log" 2>&1 &&
   other_states > "$B/other.raw" && sort "$B/other.raw" > "$B/other.after" && cmp -s "$B/other.before" "$B/other.after" &&
   [ "$(row)" = "1.37.0-6 $A install hold installed" ] &&
   [ "$(hash "$BB")" = "$(hash "$B/target")" ] && normalize_keep &&
   [ "$(readlink -f "$O/bin/sh")" = "$(readlink -f "$BB")" ] &&
   [ "$(timeout 3 "$BB" sh -c 'echo SHELL_OK')" = SHELL_OK ]; then
    printf '%s\n' "1.37.0-6 $A install hold installed" > "$B/result" || fail journal_failed
    sync; rm -f "$P" || fail journal_failed; sync; printf '%s\n' busybox_recovery=complete; exit 0
fi
restore_files || fail restore_failed
"$OPKG" flag hold busybox >> "$B/opkg.log" 2>&1 || :
fail package_state_requires_review
