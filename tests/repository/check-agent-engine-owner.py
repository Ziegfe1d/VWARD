#!/usr/bin/env python3
"""Producer and executor share owner resolution; recheck current ownership on dequeue."""
import os,subprocess,re,tempfile
from pathlib import Path
src=Path(__file__).resolve().parents[2]; shell=os.getenv("TEST_SHELL","/bin/sh").split()
lib=src/"components/runtime/lib/vward-runtime-admission.sh"
scripts=['components/tunnel-guard/scripts/vward-tunnel-guard.sh','components/runtime/scripts/vward-cron-supervisor.sh']
with tempfile.TemporaryDirectory() as td:
 t=Path(td);a=t/'a';v=t/'v';a.mkdir();v.mkdir();ab=t/'awg';vb=t/'xray'
 for b in (ab,vb): b.touch();b.chmod(0o700)
 env=os.environ|dict(VWARD_AWG_ETC=str(a),VWARD_VLESS_ETC=str(v),VWARD_AWG_ENGINE_BIN=str(ab),VWARD_VLESS_ENGINE_BIN=str(vb))
 def both(expect,rc):
  for f in scripts:
   fn=re.search(r'^engine_of\(\)\n\{\n[\s\S]*?^\}\n',(src/f).read_text(),re.M)[0]
   p=subprocess.run(shell+['-c','. "$1";\n'+fn+'engine_of OpkgTun2','sh',str(lib)],env=env,capture_output=True,text=True,timeout=4)
   assert p.returncode==rc and p.stdout.strip()==expect,(f,p.returncode,p.stdout,rc,expect)
 (v/'tunnels.tsv').write_text('v1\tOpkgTun2\n')
 both(str(vb),0); print('PASS unique Xray owner')
 (a/'tunnels.tsv').write_text('t1\tOpkgTun2\n')
 both('',75); print('PASS duplicate owners: no engine chosen')
 (v/'tunnels.tsv').unlink();both(str(ab),0); print('PASS current AWG owner re-evaluated')
 (a/'tunnels.tsv').write_text('t1\tOpkgTun2\nt2\tOpkgTun2\n');both('',75); print('PASS ambiguous in one module')
 (a/'tunnels.tsv').unlink();both('',1); print('PASS native or unconfigured: no module')
