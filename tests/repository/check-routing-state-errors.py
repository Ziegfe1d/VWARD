#!/usr/bin/env python3
"""Run production failure branches: unknown config is not absence; retain DNS ownership."""
import re
import os
import subprocess
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
REC = ROOT / 'components/route-reconciler/scripts/vward-route-reconciler.sh'
DNS = ROOT / 'components/ads-privacy-guard/scripts/vward-ads-privacy-dns-guard.sh'
ADMISSION = ROOT / 'components/runtime/lib/vward-runtime-admission.sh'
SHELL = [os.environ['RS6_BUSYBOX'], 'ash'] if os.environ.get('RS6_BUSYBOX') else ['sh']


def function(path, name):
    # Legacy admission includes a subshell function (its mode-library sourcing
    # must not alter the caller). Extract brace or subshell bodies.
    m = re.search(r'^' + name + r'\(\)\s*\n?(?:\{\n.*?^\}|\(\n.*?^\))', path.read_text(), re.M | re.S)
    assert m, name
    return m.group(0) + '\n'


# Exercise the real strict legacy admission, not a bypassing ownership stub.
# The fixture represents old recorded local domain bindings without a current
# AGH configuration; no global DNS removal is authorized.
legacy_functions = ''.join(function(DNS, name) for name in (
    'agh_port', 'agh_dns_host', 'ndm_running', 'legacy_dns_endpoint',
    'legacy_configured_endpoint', 'legacy_ledger_safe', 'legacy_recorded_domain',
    'legacy_candidate', 'legacy_fresh_nameservers', 'legacy_global_only',
))
endpoint = '127.0.0.1:65053'
legacy_call = {
    'agh_unbind': f"agh_unbind '{endpoint}'\n",
    'ns_release': f"ns_release '{endpoint}' 'ip name-server {endpoint} ok.example\nip name-server {endpoint} bad.example' outage\n",
}

errors = []
with tempfile.TemporaryDirectory() as d:
    t = Path(d)
    for mode in ('unknown', 'error-text', 'write-error', 'absent', 'present'):
        persist = t / 'persist'
        persist.write_text('example.org\nother.example\n')
        targets = t / 'targets'
        targets.write_text('example.org\n')
        resolver = t / 'resolve'
        resolver.write_text('#!/bin/sh\nprintf "Address 1: 203.0.113.4\\n"\n')
        resolver.chmod(0o755)
        calls = t / 'ndmc.calls'
        calls.unlink(missing_ok=True)
        cfg = {'unknown': 'return 1', 'error-text': 'printf "error: config unavailable\\n"', 'write-error': 'printf "dns-proxy\\n!\\n"', 'absent': 'printf "dns-proxy\\n!\\n"',
               'present': 'printf "object-group fqdn AdaptiveAuto\\n    include example.org\\n!\\n"'}[mode]
        hyst = t / 'hysteresis'
        hyst.mkdir(exist_ok=True)
        (hyst / 'example.org.state').unlink(missing_ok=True)
        setup = f'''. "{ADMISSION}"
STATE="{t}"
LOG="{t}/events"
HYST_DIR="{hyst}"
CHANGE="{t}/change"
TARGETS="{targets}"
PERSIST="{persist}"
GROUP=AdaptiveAuto
CONFIG_DIRTY="{t}/dirty"
DIRECT_OK_THRESHOLD=1
DIRECT_OK_MIN_INTERVAL=0
RC_TURN=0
# Supply the real current boot/profile epoch; this fixture exercises removal
# after a positive classification, not the separate local DNS admission test.
VWARD_DNS_SERVER=192.0.2.1
LOCAL_BOOT=$(cat /proc/sys/kernel/random/boot_id 2>/dev/null)
[ -n "$LOCAL_BOOT" ] || LOCAL_BOOT=$(awk '$1=="btime" {{print $2;exit}}' /proc/stat 2>/dev/null)
LOCAL_DNS_EPOCH="$LOCAL_BOOT:$VWARD_DNS_SERVER"
force_vpn_match() {{ return 1; }}
classify_isp_vs_vpn() {{ echo 'ISP_OK|0|200|0|200'; }}
ndmc() {{ printf '%s\\n' "$*" >> "{calls}"; return 1; }}
vward_running_config() {{ {cfg}; }}
'''
        script = setup + ''.join(function(REC, name) for name in (
            'adaptive_names', 'safe_name', 'save_state', 'rc_turn_check', 'rc_turn_give',
        ))
        script += function(REC, 'remove_adaptive').replace('/opt/bin/vward-route-resolve4.sh', str(resolver)).replace('/opt/var/backups/vward/route-reconciler', str(t / 'backups'))
        # Fail only the intended persist commit, not the new prerequisite
        # hysteresis publication, which must succeed before native removal.
        script += ('mv() { last=; for arg do last=$arg; done; [ "$last" != "$PERSIST" ] || return 1; command mv "$@"; }\n' if mode == 'write-error' else '') + 'remove_adaptive example.org\n'
        r = subprocess.run(SHELL + ['-c', script], capture_output=True, text=True)
        # The real shared lock must be acquired and released before accepting
        # a persist assertion. Early refusal cannot masquerade as preservation.
        if not calls.exists() or calls.read_text() != '-c no object-group fqdn AdaptiveAuto include example.org\n':
            errors.append(mode + ': production removal branch not reached: ' + r.stderr.strip())
        if (t / 'change').exists(): errors.append(mode + ': own shared lock not released')
        want = 'other.example\n' if mode == 'absent' else 'example.org\nother.example\n'
        if persist.read_text() != want: errors.append(mode + ': lost persist')
        state = t / 'example.org.state'
        if mode != 'absent' and state.exists() and 'STATUS=DIRECT_OK\n' in state.read_text():
            errors.append(mode + ': false DIRECT_OK')
        state.unlink(missing_ok=True)
        (t / 'example.org.state.tmp').unlink(missing_ok=True)
    # When the new hysteresis evidence cannot be committed, the production
    # function must refuse before any native removal and retain the list.
    persist.write_text('example.org\nother.example\n')
    calls.unlink(missing_ok=True)
    (hyst / 'example.org.state').unlink(missing_ok=True)
    script = setup + ''.join(function(REC, name) for name in (
        'adaptive_names', 'safe_name', 'save_state', 'rc_turn_check', 'rc_turn_give',
    ))
    script += function(REC, 'remove_adaptive').replace('/opt/bin/vward-route-resolve4.sh', str(resolver)).replace('/opt/var/backups/vward/route-reconciler', str(t / 'backups'))
    script += 'mv() { last=; for arg do last=$arg; done; case "$last" in "$HYST_DIR"/*) return 1;; esac; command mv "$@"; }\nremove_adaptive example.org\n'
    r = subprocess.run(SHELL + ['-c', script], capture_output=True, text=True)
    if r.returncode == 0 or calls.exists() or (t / 'change').exists() or persist.read_text() != 'example.org\nother.example\n':
        errors.append('hysteresis write-error: native removal not held or persist changed')
    for operation in ('agh_unbind', 'ns_release'):
        ledger = t / 'bindings'
        original = 'ok.example 127.0.0.1:65053\nbad.example 127.0.0.1:65053\nmanual.example ext\nretry.example failed 42\n'
        ledger.write_text(original)
        calls.unlink(missing_ok=True)
        script = f'''AGH_BIND="{ledger}"
CHAIN_DIR="{t}"
LAN=192.0.2.1
AGH_YAML=
ndm() {{ printf '%s\\n' "$*" >> "{calls}"; case "$*" in *bad.example*) return 1 ;; *) return 0 ;; esac; }}
ads_log() {{ :; }}
ads_epoch() {{ echo 123; }}
chain_line() {{ return 1; }}
'''
        script += legacy_functions + function(DNS, operation) + legacy_call[operation]
        subprocess.run(SHELL + ['-c', script], capture_output=True, text=True, check=True)
        observed = calls.read_text().splitlines() if calls.exists() else []
        want_calls = [f'no ip name-server {endpoint} {d}' for d in ('ok.example', 'bad.example')]
        if sorted(observed) != sorted(want_calls): errors.append(operation + ': exact production removal branch not reached')
        got = ledger.read_text() if ledger.exists() else ''
        if got != original.split('\n', 1)[1]: errors.append(operation + ': unconfirmed/foreign ownership discarded')
    # Real ndm reply validation: rc=0 text errors are refusals. A failed local
    # rename retains the authoritative ledger even after an external removal.
    for operation in ('agh_unbind', 'ns_release'):
        for fault in ('text-error', 'mv-error', 'repeat'):
            ledger = t / 'ledger'
            original = 'ok.example 127.0.0.1:65053\nbad.example 127.0.0.1:65053\nmanual.example ext\nretry.example failed 42\n'
            ledger.write_text(original)
            transport = t / 'ndmc'
            calls.unlink(missing_ok=True)
            transport.write_text(f'#!/bin/sh\nprintf \"%s\\n\" \"$2\" >> \"{calls}\"\ncase \"$*\" in *bad.example*) echo \"error: refused\";; *) echo ok;; esac\n')
            transport.chmod(0o755)
            script = f'''AGH_BIND="{ledger}"
CHAIN_DIR="{t}"
NDMC="{transport}"
VWARD_KCACHE="{t}/cache"
LAN=192.0.2.1
AGH_YAML=
ads_log() {{ :; }}
ads_epoch() {{ echo 123; }}
chain_line() {{ return 1; }}
'''
            script += function(DNS, 'ndm') + legacy_functions + function(DNS, operation)
            if fault == 'mv-error': script += 'mv() { return 1; }\n'
            script += legacy_call[operation] * (2 if fault == 'repeat' else 1)
            r = subprocess.run(SHELL + ['-c', script], capture_output=True, text=True)
            observed = calls.read_text().splitlines() if calls.exists() else []
            # Refused writes must reach the transport. A second retry must never
            # re-remove the successful row; only the retained exact binding is retried.
            want_calls = [f'no ip name-server {endpoint} {d}' for d in ('ok.example', 'bad.example')]
            if fault == 'repeat': want_calls.append(f'no ip name-server {endpoint} bad.example')
            if fault == 'mv-error' and operation == 'ns_release':
                # Its staged ledger update may fail immediately after ok.example
                # (awk order is unspecified). In this case only that call is required.
                if f'no ip name-server {endpoint} ok.example' not in observed or any(c not in want_calls for c in observed):
                    errors.append(operation + '/' + fault + ': exact transport branch not reached')
            elif sorted(observed) != sorted(want_calls):
                errors.append(operation + '/' + fault + ': exact transport branch not reached')
            want = original if fault == 'mv-error' else original.split('\n', 1)[1]
            if ledger.read_text() != want: errors.append(operation + '/' + fault + ': lost retry evidence')
            if fault == 'mv-error' and r.returncode == 0: errors.append(operation + ': failed ledger write reported success')
    # Admission holds must be genuine: no mutation even when a native row is
    # visible. Exercise the same helpers for reserved listeners, ambiguous
    # ledger ownership, unsafe file permissions and qualified native scope.
    for operation in ('agh_unbind', 'ns_release'):
        for fault in ('reserved', 'duplicate-ledger', 'unsafe-ledger', 'qualified-native'):
            if fault == 'qualified-native' and operation == 'agh_unbind':
                # Its production caller handles native preflight separately.
                continue
            ledger = t / 'unsafe-bindings'
            ns = '127.0.0.1:65155' if fault == 'reserved' else endpoint
            original = f'ok.example {ns}\n'
            if fault == 'duplicate-ledger': original *= 2
            ledger.write_text(original)
            ledger.chmod(0o666 if fault == 'unsafe-ledger' else 0o600)
            calls.unlink(missing_ok=True)
            script = f'''AGH_BIND="{ledger}"
CHAIN_DIR="{t}"
LAN=192.0.2.1
AGH_YAML=
ndm() {{ printf '%s\\n' "$*" >> "{calls}"; return 0; }}
ads_log() {{ :; }}
ads_epoch() {{ echo 123; }}
'''
            script += legacy_functions + function(DNS, operation)
            native = f'ip name-server {ns} ok.example' + (' on WAN' if fault == 'qualified-native' else '')
            script += f"agh_unbind '{ns}'\n" if operation == 'agh_unbind' else f"ns_release '{ns}' '{native}' outage\n"
            subprocess.run(SHELL + ['-c', script], capture_output=True, text=True, check=True)
            if calls.exists() or ledger.read_text() != original:
                errors.append(operation + '/' + fault + ': unproven ownership changed')
    # Caller-level transaction: the transport really removes an owned native
    # row and acknowledges it, but a staged or final ledger rename fails. The
    # failed ledger must not disappear, and its physical removal count must not
    # be promoted to successful complete release / orphan recovery.
    for caller in ('release_all', 'orphan_sync'):
        for fault in ('staged-rename', 'final-rename', 'none'):
            ct = t / (caller + '-' + fault)
            ct.mkdir()
            ledger = ct / 'bindings'
            original = f'ok.example {endpoint}\n'
            ledger.write_text(original)
            rc = ct / 'running-config'
            owned = f'ip name-server {endpoint} ok.example'
            foreign = f'ip name-server {endpoint} foreign.example'
            rc.write_text(owned + '\n' + foreign + '\n')
            calls = ct / 'calls'; log = ct / 'events'; bell = ct / 'bell'
            (ct / 'orphan.65053.since').write_text('123\n')
            (ct / 'orphan.65053.n').write_text('2\n')
            profile = ct / 'profile.sh'
            profile.write_text(f'vward_note() {{ printf note >> "{bell}"; }}\n')
            transport = ct / 'ndmc'
            transport.write_text(f'''#!/bin/sh
printf '%s\\n' "$2" >> "{calls}"
case "$2" in
    "show running-config") cat "{rc}" ;;
    "no {owned}") grep -vxF '{owned}' "{rc}" > "{rc}.tmp" && mv "{rc}.tmp" "{rc}" && echo ok ;;
    "system configuration save") echo ok ;;
    *) echo "error: unexpected mutation"; exit 1 ;;
esac
''')
            transport.chmod(0o755)
            script = f'''AGH_BIND="{ledger}"
CHAIN_DIR="{ct}"
NDMC="{transport}"
VWARD_NDMC="{transport}"
VWARD_KCACHE="{ct}/cache"
ADS_DEVICE_PROFILE_LIB="{profile}"
LAN=192.0.2.1
AGH_YAML=
CHAIN_OBSERVE=1
ORPHAN_EVERY=4
ads_log() {{ printf '%s\\n' "$*" >> "{log}"; }}
ads_epoch() {{ echo 999; }}
orphan_listening() {{ return 1; }}
orphan_settling() {{ return 1; }}
chain_may_take_out() {{ return 0; }}
'''
            script += function(DNS, 'ndm') + legacy_functions + function(DNS, 'ns_release')
            script += ''.join(function(DNS, name) for name in ('would_take_out', 'chain_out_mark', caller))
            if fault != 'none':
                # Only fail the designated ledger rename, not native transport
                # mutation, rate-limit bookkeeping or any unrelated command.
                pattern = '"$AGH_BIND".keep.*' if fault == 'staged-rename' else '"$AGH_BIND"'
                script += f'mv() {{ last=; for arg do last=$arg; done; case "$last" in {pattern}) return 1 ;; esac; command mv "$@"; }}\n'
            script += caller + '\n'
            r = subprocess.run(SHELL + ['-c', script], capture_output=True, text=True)
            actual_calls = calls.read_text().splitlines() if calls.exists() else []
            if actual_calls != ['show running-config', 'no ' + owned, 'system configuration save'] or rc.read_text() != foreign + '\n':
                errors.append(caller + '/' + fault + ': physical exact removal/save not observed')
            events = log.read_text() if log.exists() else ''
            if fault != 'none':
                if r.returncode == 0: errors.append(caller + '/' + fault + ': ledger failure reported success')
                if ledger.read_text() != original: errors.append(caller + '/' + fault + ': retry evidence lost')
                if 'DNS_RELEASED|' in events or 'DNS_ORPHAN_OUT|' in events or bell.exists():
                    errors.append(caller + '/' + fault + ': completion announced despite uncertainty')
                pending = 'DNS_RELEASE_PENDING|' if caller == 'release_all' else f'DNS_ORPHAN_PENDING|ns={endpoint}|'
                if pending + 'lines=1|reason=legacy_release_incomplete' not in events:
                    errors.append(caller + '/' + fault + ': partial count/failure not reported')
                if caller == 'release_all' and r.stdout.strip() != 'released=1':
                    errors.append(caller + '/' + fault + ': physical count not retained')
                if (ct / 'state').exists():
                    errors.append(caller + '/' + fault + ': chain state published before ledger commit')
                if (ct / 'outs').exists() or not (ct / 'orphan.65053.since').exists() or not (ct / 'orphan.65053.n').exists():
                    errors.append(caller + '/' + fault + ': retry opportunity consumed')
            else:
                if r.returncode != 0 or ledger.exists() or (ct / 'state').read_text() != 'partial\n':
                    errors.append(caller + '/none: successful exact retirement was not committed')
                if caller == 'release_all':
                    if r.stdout.strip() != 'released=1' or 'DNS_RELEASED|lines=1|' not in events:
                        errors.append(caller + '/none: successful count not reported')
                elif not (ct / 'outs').exists() or (ct / 'orphan.65053.since').exists() or not bell.exists():
                    errors.append(caller + '/none: successful recovery not recorded')
if errors: raise SystemExit('ROUTING_STATE_ERRORS=FAIL: ' + '; '.join(errors))
print('ROUTING_STATE_ERRORS=PASS')
