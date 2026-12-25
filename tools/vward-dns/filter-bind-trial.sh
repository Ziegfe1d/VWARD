#!/bin/sh
# Native verification only, never installed or run automatically.
set -efu
PATH=/opt/bin:/opt/sbin:/usr/sbin:/usr/bin:/sbin:/bin
export PATH
umask 077
[ "$#" -ge 3 ] || { echo "usage: filter-bind-trial.sh BIN STATE trial|restore [args]" >&2; exit 2; }
bin=$1 state=$2 action=$3
shift 3
case "$bin" in /*) [ -x "$bin" ] && [ -f "$bin" ] && [ ! -L "$bin" ] || exit 2 ;; *) exit 2 ;; esac
case "$state" in /*) [ -d "$state" ] && [ ! -L "$state" ] && [ -O "$state" ] || exit 2 ;; *) exit 2 ;; esac
case "$action" in trial|restore) ;; *) exit 2 ;; esac
admission=/opt/lib/vward/vward-runtime-admission.sh
[ -r "$admission" ] || { echo "error=admission_library_unavailable" >&2; exit 1; }
. "$admission"
locked=0
cleanup() {
    rc=$?
    trap '' HUP INT TERM
    if [ "$locked" = 1 ]; then vward_lock_release /tmp/vward-route-change.lock || rc=1; fi
    vward_admission_leave
    trap - EXIT
    exit "$rc"
}
trap cleanup EXIT
trap 'exit 130' HUP INT TERM
vward_admission_enter dns-pilot || exit 1
vward_lock_take /tmp/vward-route-change.lock || exit 1
locked=1
VWARD_FILTER_TRIAL_LOCK=held-by-filter-binding-wrapper "$bin" "binding-$action" -state "$state" "$@"
