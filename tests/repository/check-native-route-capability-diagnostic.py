#!/usr/bin/env python3
"""BusyBox capability diagnostic: preserve unknown, never disclose route data."""
from pathlib import Path
import os,subprocess,tempfile

ROOT=Path(__file__).resolve().parents[2]
with tempfile.TemporaryDirectory() as work:
    work=Path(work)
    exe=work/'fixture-ip'
    exe.write_text('''#!/bin/sh
case "$*" in
 '-f inet -o rule list')
   printf '0: from all lookup local\\n110: from 192.0.2.2 iif sample-fixture lookup 136\\n';;
 '-f inet -o route list table main')
   if [ "${VWARD_FIXTURE_LARGE:-0}" = 1 ]; then
      awk 'BEGIN{for(i=0;i<2060;i++) print "default via 198.18.0.2 dev sample-fixture"}'; exit 0
   fi
   printf 'default via 198.18.0.2 dev sample-fixture\\nunreachable 198.51.100.10 table 136 metric 32760\\n';;
 '-f inet6 -o rule list') echo 'sample-fixture unsupported' >&2; exit 1;;
 '-f inet6 -o route list table main') echo 'sample-fixture malformed sentinel';;
 *) echo 'sample-fixture unexpected command' >&2; exit 99;;
esac
''')
    exe.chmod(0o755)
    env=os.environ | {'VWARD_ROUTE_DIAG_IP':str(exe),'VWARD_ROUTE_DIAG_TMP':str(work),'TERM':'xterm'}
    busybox=os.environ.get('VWARD_STAND_BUSYBOX')
    shell=[busybox,'ash'] if busybox else ['sh']
    script=str(ROOT/'tools/termius/diag-native-route-capabilities.txt')
    a=subprocess.run(shell+['-n',script],capture_output=True,env=env)
    assert a.returncode==0,a.stderr
    a=subprocess.run(shell+[script],capture_output=True,text=True,env=env,timeout=20)
    assert a.returncode==0,a.stderr
    report=(work/'last_vward-native-route-capabilities.txt').read_text()
    assert '[ OK ] family=inet kind=rule rows=2 iif=1 table=2 terminal=0' in report
    assert '[ OK ] family=inet kind=route rows=2 iif=0 table=1 terminal=1' in report
    assert '[ WARNING ] family=inet6 kind=rule state=unknown rc=1' in report
    assert '[ WARNING ] family=inet6 kind=route state=unknown malformed=1' in report
    assert 'attachment=unverified' in report
    for private in ('192.0.2.2','198.18.0.2','198.51.100.10','sample-fixture'):
        assert private not in report and private not in a.stdout and private not in a.stderr
    a=subprocess.run(shell+[script],capture_output=True,text=True,env=env | {'VWARD_FIXTURE_LARGE':'1'},timeout=20)
    assert a.returncode==0,a.stderr
    report=(work/'last_vward-native-route-capabilities.txt').read_text()
    assert '[ WARNING ] family=inet kind=route state=unknown truncated=2048' in report
print('NATIVE_ROUTE_CAPABILITY_DIAGNOSTIC=PASS')
