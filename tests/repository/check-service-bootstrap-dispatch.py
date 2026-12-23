#!/usr/bin/env python3
"""Stock explicit VPN dispatch, absence of legacy fallback, pending scope interlock."""
import hashlib
import tempfile
from pathlib import Path
from service_fixture import Services

with tempfile.TemporaryDirectory() as td:
    s=Services(Path(td));s.cfg.write_text(s.cfg.read_text()+"interface OpkgTun1\n!\n")
    before=s.cfg.read_text()
    journal=s.tmp/"journal";journal.mkdir()
    core=s.tmp/"core";calls=s.tmp/"calls"
    core.write_text(f"""#!/bin/sh
printf '%s\\n' "$*" >> '{calls}'
[ "$1" = service-bootstrap ] || exit 99
[ "$(cat "$4/pid")" = "$PPID" ] || exit 98
echo lock-verified >> '{calls}'
echo 'native phase held'; exit 75
""")
    core.chmod(0o755)
    s.env.update(VWARD_CORE_BIN=str(core),VWARD_CORE_JOURNAL=str(journal))
    r=s.run("service","on","claude.ai","OpkgTun1")
    assert r.returncode!=0 and "service_bootstrap_held" in r.stdout and s.cfg.read_text()==before and not s.state.exists(),(r.stdout,r.stderr)
    assert "service-bootstrap " in calls.read_text() and "claude.ai OpkgTun1" in calls.read_text() and "lock-verified" in calls.read_text()
    prefix="service-bootstrap-"+hashlib.sha256(b"claude.ai").hexdigest()[:16]+"-1"
    (journal/prefix).mkdir();(journal/prefix/"pending").write_text("{}")
    r=s.run("service","on","claude.ai","auto")
    assert r.returncode!=0 and "core_journal_blocked" in r.stdout and s.cfg.read_text()==before
    r=s.run("service","on","claude.ai","OpkgTun1")
    assert r.returncode!=0 and "service_bootstrap_held" in r.stdout and calls.read_text().count("service-bootstrap ")==2
# Explicit OFF on the new marker, and recovery after local row removal.
with tempfile.TemporaryDirectory() as td:
    s=Services(Path(td)); h=hashlib.sha256(b"claude.ai").hexdigest()[:16]
    g="VwardService-"+h
    s.cfg.write_text(s.cfg.read_text().replace("dns-proxy\n","dns-proxy\n    route object-group "+g+" OpkgTun1 auto reject\n")+"interface OpkgTun1\n!\nobject-group fqdn "+g+"\n    description VWARD-service-bootstrap-"+h+"-1\n    include claude.ai\n!\n")
    s.enabled(g,"OpkgTun1");before=s.cfg.read_text();journal=s.tmp/"journal";journal.mkdir()
    core=s.tmp/"core";calls=s.tmp/"calls"
    core.write_text(f"""#!/bin/sh
printf '%s\\n' "$*" >> '{calls}'
[ "$1" = service-bootstrap-off ] || exit 99
[ "$(cat "$3/pid")" = "$PPID" ] || exit 98
echo off-lock-verified >> '{calls}'
echo 'native OFF held'; exit 75
""")
    core.chmod(0o755)
    s.env.update(VWARD_CORE_BIN=str(core),VWARD_CORE_JOURNAL=str(journal))
    r=s.run("service","off","claude.ai")
    assert r.returncode!=0 and "service_bootstrap_held" in r.stdout and s.cfg.read_text()==before and s.state.exists(),(r.stdout,r.stderr)
    pending=journal/("service-bootstrap-"+h+"-off-1");pending.mkdir();(pending/"pending").write_text("{}")
    s.state.unlink()
    r=s.run("service","off","claude.ai")
    assert r.returncode!=0 and "service_bootstrap_held" in r.stdout and calls.read_text().count("service-bootstrap-off ")==2 and calls.read_text().count("off-lock-verified")==2,(r.stdout,r.stderr)

print("SERVICE_BOOTSTRAP_DISPATCH=PASS")
