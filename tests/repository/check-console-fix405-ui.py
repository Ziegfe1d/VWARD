#!/usr/bin/env python3
"""Run executable browser-independent UI regression fixtures in repository CI."""
from pathlib import Path
import shutil,subprocess
root=Path(__file__).resolve().parent
assert shutil.which('node'), 'node is required for fix405 UI regression fixtures'
for name in ['page-fanout','export-feedback','tunnel-feedback','entware-integrity-ui','dns-availability']:
    subprocess.run(['node',str(root/f'check-console-{name}.cjs')],check=True,timeout=20)
print('CONSOLE_FIX405_UI=PASS')
