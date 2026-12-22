#!/usr/bin/env python3
"""The stock media DNS gate must not turn a partial resolver row into permission."""
from pathlib import Path
import os
import shutil
import subprocess
import tempfile

root = Path(__file__).resolve().parent
src = (root / "pilot.sh").read_text()
start = src.index("auto_default_dns_unfiltered() {")
fn = src[start:src.index("\n}\n", start) + 3]
cases = (
    ("ordinary IPv4", "dns_server = 192.0.2.53:53 .\n", 0),
    ("explicit valid port", "dns_server = 192.0.2.53:9 .\n", 0),
    ("IPv6 without router identity", "dns_server = [2001:db8::53]:53 .\n", 1),
    ("verified IPv4 loopback", "dns_server = 127.0.0.1:5300 .\n", 2),
    ("verified local LAN", "dns_server = 192.0.2.1:65155 .\n", 2),
    ("verified compressed IPv6 loopback", "dns_server = [::1]:5300 .\n", 2),
    ("expanded IPv6 loopback", "dns_server = [0:0:0:0:0:0:0:1]:5300 .\n", 2),
    ("mixed local and ordinary", "dns_server = 192.0.2.53 .\ndns_server = 127.0.0.1:5300 .\n", 2),
    ("missing default", "dns_server = 192.0.2.2 site.example.\n", 1),
    ("unknown endpoint", "dns_server = UNAVAILABLE .\n", 1),
    ("malformed IPv4", "dns_server = 999.0.2.53:53 .\n", 1),
    ("bad port", "dns_server = 192.0.2.53:65536 .\n", 1),
    ("extra data", "dns_server = 192.0.2.53:53 . partial\n", 1),
    ("malformed compressed IPv6", "dns_server = [:1]:53 .\n", 1),
    ("multiple compression IPv6", "dns_server = [::0::1]:53 .\n", 1),
    ("all interfaces IPv6", "dns_server = [::]:53 .\n", 1),
    ("mapped loopback uncertain", "dns_server = [::ffff:127.0.0.1]:53 .\n", 1),
    ("bad row with valid row", "dns_server = unavailable .\ndns_server = 192.0.2.53:53 .\n", 1),
)
shells = [["sh"]]
if shutil.which("busybox"):
    shells.append(["busybox", "ash"])
with tempfile.TemporaryDirectory() as path:
    path = Path(path)
    f = path / "ndnproxy.conf"
    for shell in shells:
        fails = []
        env = os.environ | {"VWARD_NDNPROXY_CONF": str(f), "PILOT_ADDRESS": "192.0.2.1"}
        if shell[0] == "busybox":
            applets = path / "applets"
            applets.mkdir()
            (applets / "awk").symlink_to(Path(shutil.which("busybox")).resolve())
            env["PATH"] = str(applets) + os.pathsep + env["PATH"]
        for label, content, want in cases:
            f.write_text(content)
            r = subprocess.run(shell + ["-c", fn + "\nauto_default_dns_unfiltered"],
                               env=env,
                               timeout=3, capture_output=True)
            if r.returncode != want:
                fails.append(f"{label}: got {r.returncode}, expected {want}")
        if fails:
            raise SystemExit("\n".join(fails))
        print(f"EFFECTIVE_DEFAULT=PASS {' '.join(shell)} {len(cases)}")
