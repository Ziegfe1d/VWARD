#!/usr/bin/env python3
"""Exercise the actual candidate builder with the inherited cap and exact two-mode contents."""
from pathlib import Path
import gzip
import hashlib
import json
import os
import random
import shutil
import stat
import subprocess
import tarfile
import tempfile

repo = Path(__file__).resolve().parents[2]
with tempfile.TemporaryDirectory() as td:
    work = Path(td)
    root = work / "repo"
    for p in ("scripts", "config/components", "config/updater"):
        (root / p).mkdir(exist_ok=True, parents=True)
    for name in ("build-update-candidate.sh", "recompress-v1-gzip.py"):
        if (repo / "scripts" / name).exists():
            shutil.copy2(repo / "scripts" / name, root / "scripts" / name)
    (root / "VERSION").write_text("0.0.1-test\n")
    rng = random.Random(17013)
    # Real block repetition and short quoted strings; the two encoders produce different sizes.
    corpus = [rng.randbytes(i) for i in range(3, 512)]
    data = b"".join(rng.choice(corpus) for _ in range(4096))
    (root / "blob").write_bytes(data)
    (root / "run").write_bytes(b"#!/bin/sh\nexit 0\n")
    (root / "config/components/package-map.tsv").write_text(
        "assets\tblob\t/opt/share/vward/file\t0644\ncli\trun\t/opt/bin/sample\t0755\n")
    config = root / "config/updater/update.conf.production"
    def build(tag, cap, method, lib=None, want=True):
        config.write_text(f"max_package_size={cap}\n")
        dst = work / tag
        env = dict(os.environ, VWARD_V1_GZIP=method)
        if lib is not None:
            env["VWARD_V1_LIBDEFLATE"] = str(lib)
        p = subprocess.run(["bash", root/"scripts/build-update-candidate.sh", dst],
                           env=env, capture_output=True, timeout=60)
        assert bool(p.returncode == 0) == want, (tag, p.returncode, p.stderr)
        assert (dst/"candidate-metadata.json").is_file() == want
        if not want:
            return
        meta = json.loads((dst/"candidate-metadata.json").read_bytes())
        out = (dst/meta["package_file"]).read_bytes()
        assert len(out) == meta["package_size"] <= cap
        assert hashlib.sha256(out).hexdigest() == meta["package_sha256"]
        assert meta["file_count"] == 2 and not meta["signed"]
        return out
    build("invalid", 16777216, "guess", want=False)
    stock = build("stock", 16777216, "auto", lib=work/"missing")
    dense = build("dense", 16777216, "libdeflate-12")
    assert gzip.decompress(stock) == gzip.decompress(dense)
    assert dense[3:8] == b"\0"*5 and len(dense) < len(stock), (len(stock), len(dense))
    assert dense == build("dense-again", 16777216, "libdeflate-12")
    assert dense == build("auto-oversize", len(stock)-1, "auto")
    assert stock == build("auto-fit-exact", len(stock), "auto", lib=work/"missing")
    build("too-large", len(dense)-1, "auto", want=False)
    build("unavailable", len(stock)-1, "auto", lib=work/"missing", want=False)
    wrong = work/"different-library"; wrong.write_bytes(b"not the pinned host tool")
    build("wrong-sha", len(stock)-1, "auto", lib=wrong, want=False)
    with tarfile.open(work/"dense/vward-0.0.1-test.tar.gz") as t:
        for path, mode, content in (("./files/opt/share/vward/file",0o644,data),
                                    ("./files/opt/bin/sample",0o755,(root/"run").read_bytes())):
            entry = t.getmember(path)
            assert stat.S_IMODE(entry.mode) == mode and t.extractfile(entry).read() == content
    print(f"V1_DENSE_CAP=PASS stock={len(stock)} dense={len(dense)} 9 paths; tar bytes, modes, cap and zero mtime")
