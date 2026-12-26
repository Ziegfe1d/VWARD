#!/usr/bin/env python3
"""Actual full-health entry point records activation without triggering rollback."""
import os
from pathlib import Path
import shutil
import subprocess
import tempfile

ROOT=Path(__file__).resolve().parents[2]
HEALTH=ROOT/"components/update-engine/vward-update-health.sh"
with tempfile.TemporaryDirectory() as work:
    p=Path(work)
    root=p/"router"
    (root/"opt/share/vward").mkdir(parents=True)
    (root/"opt/bin").mkdir(parents=True)
    (root/"opt/share/vward/VERSION").write_text("0.2.0-rc.2.fix.40.1\n")
    (root/"opt/share/vward/package-map.tsv").write_text("dns\tversion\t/opt/share/vward/VERSION\t0644\n")
    h=p/HEALTH.name
    shutil.copyfile(HEALTH,h)
    (p/"vward-update-common.sh").write_text("""
VU_ROOT_PREFIX=$VWARD_ROOT_PREFIX
VU_OK=0
VU_HEALTH_ERROR=41
VU_CONFIG_ERROR=42
vu_log(){ printf '%s %s\\n' "$1" "$2"; }
vu_die(){ echo "$2" >&2; exit "$1"; }
""")
    helper=root/"opt/bin/vward-dns-media.sh"
    calls=p/"calls"
    helper.write_text('''#!/bin/sh
echo "$1" >> "$CALLS"
case "$1" in media-generation) cat "$MEDIA_REPORT";; auto-generation) cat "$AUTO_REPORT";; *) exit 99;; esac
''')
    helper.chmod(0o700)
    media=p/"media";auto=p/"auto"
    env=os.environ | {
        "VWARD_ROOT_PREFIX":str(root),"CALLS":str(calls),"MEDIA_REPORT":str(media),"AUTO_REPORT":str(auto),
    }
    def check(m,a,expected,level="WARN"):
        media.write_text(m);auto.write_text(a)
        calls.write_text("")
        r=subprocess.run(["sh",str(h),"full"],env=env,capture_output=True,text=True,timeout=10)
        assert r.returncode==0,(r.stdout,r.stderr)
        assert level+" Scoped DNS activation: "+expected in r.stdout,r.stdout
        assert calls.read_text().splitlines()==["media-generation","auto-generation"]
    old="installed=1\ngeneration=legacy\nactivation=degraded\nstate=resolver_unavailable\ndeferred=none\n"
    active="installed=1\ngeneration=current\nactivation=active\nstate=preserved\ndeferred=none\n"
    off="installed=1\ngeneration=not_required\nactivation=not_required\nstate=off\ndeferred=none\n"
    check(old,active,"media=degraded (installed=1 generation=legacy state=resolver_unavailable deferred=none); auto=active (installed=1 generation=current state=preserved deferred=none)")
    check(off,off,"media=not_required (installed=1 generation=not_required state=off deferred=none); auto=not_required (installed=1 generation=not_required state=off deferred=none)","INFO")
    check(old.replace("activation=degraded","activation=active"),active,"media=unverified; auto=active (installed=1 generation=current state=preserved deferred=none)")
    check("state=preserved\nunsanitized output\n",old,"media=unverified; auto=degraded (installed=1 generation=legacy state=resolver_unavailable deferred=none)")
    check(active.replace("activation=active","activation=active=other"),active,"media=unverified; auto=active (installed=1 generation=current state=preserved deferred=none)")
print("DNS_UPDATE_ACTIVATION=PASS (degraded is committed, not_required, inconsistent and malformed are not certified)")
