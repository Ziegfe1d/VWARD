#!/usr/bin/env python3
"""A slow first source must not make the export unbounded across all sources."""
import gzip,os,subprocess,tempfile,shutil,time
from pathlib import Path
from datetime import datetime
ROOT=Path(__file__).resolve().parents[2]
API=Path(os.environ.get('VWARD_TEST_API',ROOT/'web/cgi-bin/api.cgi'))
with tempfile.TemporaryDirectory() as td:
    r=Path(td); logs=r/'opt/var/log'; archives=logs/'vward/archive';archives.mkdir(parents=True);(r/'tmp').mkdir()
    now=datetime.now();stamp=now.strftime('%Y-%m-%d %H:%M:%S')
    with gzip.open(archives/('vward-wan-guard.log.'+now.strftime('%Y%m%d-%H%M%S')+'.gz'),'wt') as gz:
        gz.write(stamp+'|WAN first source\n')
    (logs/'vward-tunnel-guard.log').write_text(stamp+'|TUNNEL next source\n')
    profile=r/'profile';profile.write_text("vward_profile_load(){ return 1; }\ngzip(){ sleep 13; command gzip \"$@\"; }\n")
    env=os.environ|{'VWARD_ROOT_PREFIX':str(r),'VWARD_PROFILE_LIB':str(profile),'VWARD_LOG_ROOT':str(logs),
      'VWARD_CONSOLE_CACHE_DIR':str(r/'cache'),'VWARD_CONSOLE_AUTH_CONF':str(r/'noauth'),
      'JQ':shutil.which('jq'),'CURL':'/bin/false','REQUEST_METHOD':'GET','QUERY_STRING':'action=log&name=vward&history=1&timeline=1&hours=24'}
    start=time.monotonic()
    p=subprocess.run(['sh',str(API)],env=env,text=True,capture_output=True,timeout=20)
    elapsed=time.monotonic()-start
    assert p.returncode==0,p.stderr
    body=p.stdout.partition('\n\n')[2]
    assert 'WAN first source' in body,body
    assert '@@VWARD-LOG tunnel\nЖурнал недоступен: лимит времени выгрузки.' in body,body
    assert 'TUNNEL next source' not in body,body
    assert '@@VWARD-LOG off' in body and '@@VWARD-LOG policysync' in body,'all sources must be explicitly represented'
    assert elapsed<19,elapsed
    print('HISTORY_BUDGET_EXPLICIT_PARTIAL PASS seconds=%.2f'%elapsed)
