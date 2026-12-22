#!/usr/bin/env python3
"""The pinned AWG binary and local version record commit or roll back together."""
import gzip
import hashlib
import os
from pathlib import Path
import subprocess
import tempfile

root = Path(__file__).resolve().parents[2]
src = (root / "components/tunnel-guard/scripts/vward-awg-engine.sh").read_text()
pin = "8b25dc552a32a167d14c311af26f518df28a862003c7d9875d1493010f3055c8"
assert src.count(pin) == 1
with tempfile.TemporaryDirectory() as work:
    base = Path(work)
    share, etc, run = [base / n for n in ("share", "etc", "run")]
    for directory in (share, etc, run):
        directory.mkdir()
    target, marker = share / "vward-awg", share / "version"
    old = b"#!/bin/sh\necho 'vward-awg 1.2.0'\n"
    new = b"#!/bin/sh\necho 'vward-awg 1.2.1'\n"
    archive = base / "fixture.gz"
    engine = base / "engine.sh"
    curl = base / "curl"
    curl.write_text('#!/bin/sh\nprintf x >> "$DOWNLOADS"\nwhile [ "$1" != -o ]; do shift; done\ncp "$ARCHIVE" "$2"\n')
    curl.chmod(0o755)
    downloads = base / "downloads"
    env = dict(os.environ, VWARD_AWG_ARCH="mipsle", VWARD_AWG_SHARE=str(share), VWARD_AWG_ETC=str(etc),
               VWARD_AWG_RUN=str(run), VWARD_AWG_LOG=str(base / "logs" / "engine.log"),
               VWARD_CURL_BIN=str(curl), ARCHIVE=str(archive), DOWNLOADS=str(downloads), TMPDIR=work)
    fake = base / "fake"
    fake.mkdir()

    def prepare(contents):
        archive.write_bytes(gzip.compress(contents))
        engine.write_text(src.replace(pin, hashlib.sha256(contents).hexdigest()).replace("PATH=/opt/bin:", f"PATH={fake}:/opt/bin:", 1))

    def baseline():
        target.write_bytes(old)
        target.chmod(0o755)
        marker.write_text("1.2.0\n")
        downloads.unlink(missing_ok=True)

    def cli(*args):
        return subprocess.run(["sh", str(engine), *args], env=env, text=True, capture_output=True, timeout=20)

    prepare(new)
    baseline()
    def read_candidate():
        result = cli("pinned-update")
        assert result.returncode == 0, result
        data = dict(line.split("=", 1) for line in result.stdout.splitlines())
        assert data.keys() == {"installed", "candidate", "os", "arch", "token"}, data
        assert (data["installed"], data["candidate"], data["os"], data["arch"]) == (
            "1.2.0", "1.2.1", "linux", "mipsle"), data
        return data["token"]

    token = read_candidate()
    assert len(token) == 64 and not downloads.exists() and not list(run.iterdir()), token
    assert target.read_bytes() == old and marker.read_text() == "1.2.0\n"
    target.chmod(0o775)
    assert cli("pinned-update").returncode != 0 and not downloads.exists(), "AWG candidate requires owner-only executable authority"
    assert cli("install-pinned", token).returncode != 0 and not downloads.exists()
    target.chmod(0o755)
    marker.chmod(0o664)
    assert cli("pinned-update").returncode != 0 and not downloads.exists(), "AWG candidate requires owner-only version authority"
    marker.chmod(0o644)
    assert cli("install-fresh").stdout == "error=candidate_required\n" and not downloads.exists()
    target.write_bytes(old + b"# different bytes, same version\n")
    blocked = cli("install-pinned", token)
    assert blocked.stdout == "error=candidate_changed\n" and not downloads.exists(), blocked
    target.write_bytes(old)
    env["VWARD_AWG_ARCH"] = "arm64"
    blocked = cli("install-pinned", token)
    assert blocked.stdout == "error=candidate_changed\n" and not downloads.exists(), blocked
    env["VWARD_AWG_ARCH"] = "mipsle"
    (share / "install.pending").write_text("interrupted\n")
    assert cli("pinned-update").returncode != 0
    blocked = cli("install-pinned", token)
    assert blocked.stdout == "error=install_recovery_required\n" and not downloads.exists(), blocked
    (share / "install.pending").unlink()

    mv = fake / "mv"
    mv.write_text('#!/bin/sh\ncase "$2" in */version.new) exit 1 ;; esac\nexec /usr/bin/mv "$@"\n')
    mv.chmod(0o755)
    result = cli("install-pinned", token)
    assert result.returncode != 0 and result.stdout.endswith("error=write_failed\n"), result
    assert target.read_bytes() == old and marker.read_text() == "1.2.0\n"
    assert not (share / "install.pending").exists()
    mv.unlink()

    baseline()
    tunnels = etc / "tunnels.tsv"
    tunnels.write_text("configured\n")
    assert cli("pinned-update").returncode != 0
    result = cli("install-pinned", token)
    assert result.returncode != 0 and result.stdout == "error=engine_in_use\n", result
    assert not downloads.exists() and target.read_bytes() == old and marker.read_text() == "1.2.0\n"
    tunnels.unlink()

    # Correct digest/initial smoke, but the committed binary fails readback.
    prepare(b"#!/bin/sh\ncase \"$0\" in */.install.*/*) echo 'vward-awg 1.2.1';; *) exit 1;; esac\n")
    result = cli("install")
    assert result.returncode != 0 and result.stdout == "error=install_readback_failed\n", result
    assert target.read_bytes() == old and marker.read_text() == "1.2.0\n"
    assert not (share / "install.pending").exists()

    prepare(new)
    mv.write_text('#!/bin/sh\ncase "$2" in */version.new) kill -KILL "$PPID"; exit 1 ;; esac\nexec /usr/bin/mv "$@"\n')
    mv.chmod(0o755)
    result = cli("install")
    assert result.returncode < 0 and (share / "install.pending").is_file(), result
    assert target.read_bytes() == new and marker.read_text() == "1.2.0\n"
    mv.unlink()
    marker.write_text("foreign\n")
    blocked = cli("install-recover")
    assert blocked.returncode != 0 and marker.read_text() == "foreign\n" and target.read_bytes() == new
    marker.write_text("1.2.0\n")
    result = cli("install-recover")
    assert result.stdout == "result=recovered\n", result
    assert target.read_bytes() == old and marker.read_text() == "1.2.0\n"
    assert not (share / "install.pending").exists()

    assert cli("install-pinned", token).stdout == "result=changed\n"
    assert target.read_bytes() == new and marker.read_text() == "1.2.1\n"
    assert cli("install").stdout == "result=unchanged\n"
    assert cli("pinned-update").returncode != 0
    assert cli("install-pinned", token).stdout == "error=candidate_changed\n"
print("AWG_INSTALL_TRANSACTION=PASS")
