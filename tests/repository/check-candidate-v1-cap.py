#!/usr/bin/env python3
"""The builder cannot pass an oversized archive to signing; smaller stock v1 stays gzip."""
import gzip, hashlib, json, shutil, subprocess, tarfile, tempfile
from pathlib import Path
repo=Path(__file__).resolve().parents[2]
with tempfile.TemporaryDirectory() as d:
    root=Path(d)/"repo"
    for p in ("scripts","config/components","config/updater"): (root/p).mkdir(parents=True,exist_ok=True)
    s=root/"scripts/build-update-candidate.sh";shutil.copy2(repo/"scripts/build-update-candidate.sh",s)
    (root/"VERSION").write_text("0.0.1-fixture\n")
    content=bytes(range(256))*100
    (root/"fixture").write_bytes(content)
    (root/"config/components/package-map.tsv").write_text("test\tfixture\t/opt/share/vward/file\t0644\n")
    config=root/"config/updater/update.conf.production"
    for i,cap in enumerate(("1","65536","65536","invalid","65536\nmax_package_size=99999")):
        config.write_text("max_package_size="+cap+"\n");out=Path(d)/str(i)
        r=subprocess.run(["bash",str(s),str(out)],capture_output=True,timeout=45)
        if i not in (1,2):
            assert r.returncode!=0 and not (out/"candidate-metadata.json").exists(),(i,r)
            assert b"cap" in r.stderr,(i,r)
            continue
        assert r.returncode==0,r.stderr
        m=json.loads((out/"candidate-metadata.json").read_bytes());f=out/m["package_file"]
        assert m["file_count"]==1 and not m["signed"] and f.stat().st_size==m["package_size"]<=65536
        assert hashlib.sha256(f.read_bytes()).hexdigest()==m["package_sha256"]
        if i==1: check=m
        else: assert m==check
        assert gzip.decompress(f.read_bytes())
        with tarfile.open(f) as t: assert t.extractfile("./files/opt/share/vward/file").read()==content
print("V1_STOCK_CAP=PASS oversized, invalid, duplicate, reproducible gzip, exact contents")
