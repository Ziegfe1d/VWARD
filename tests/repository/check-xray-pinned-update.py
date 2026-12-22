#!/usr/bin/env python3
"""Offline update of a dormant Xray with a real ZIP and a fixture archive hash."""
import hashlib
import os
from pathlib import Path
import subprocess
import tempfile
import zipfile

root = Path(__file__).resolve().parents[2]
source = (root / "components/tunnel-guard/scripts/vward-vless-engine.sh").read_text()
with tempfile.TemporaryDirectory() as work:
    base = Path(work)
    share = base / "share"
    etc = base / "etc"
    run = base / "run"
    for folder in (share, etc, run):
        folder.mkdir()
    target = share / "xray"
    target.write_text("#!/bin/sh\necho 'Xray 26.9.8'\n")
    target.chmod(0o755)
    marker = share / "version"
    marker.write_text("26.9.8\n")
    archive = base / "fixture.zip"
    with zipfile.ZipFile(archive, "w") as file:
        file.writestr("xray_softfloat", "#!/bin/sh\necho 'Xray 26.9.9'\n")
    sha = hashlib.sha256(archive.read_bytes()).hexdigest()
    pin = "e572d2cdd819318383460443140898e6117e8e0da5f0c359b25f6c890b8d81a2"
    engine = base / "engine.sh"
    engine.write_text(source.replace(pin, sha, 1))
    curl = base / "curl"
    curl.write_text("#!/bin/sh\nprintf x >> \"$DOWNLOADS\"\nwhile [ \"$1\" != -o ]; do shift; done\ncp \"$ARCHIVE\" \"$2\"\n")
    curl.chmod(0o755)
    downloads = base / "downloads"
    env = dict(os.environ, VWARD_VLESS_ARCH="mipsle", VWARD_VLESS_SHARE=str(share),
               VWARD_VLESS_ETC=str(etc), VWARD_VLESS_RUN=str(run), VWARD_VLESS_LOG=str(base / "logs" / "engine.log"),
               VWARD_CURL_BIN=str(curl), ARCHIVE=str(archive), DOWNLOADS=str(downloads), TMPDIR=work)

    def cli(*args):
        return subprocess.run(["sh", str(engine), *args], env=env, text=True, capture_output=True, timeout=15)

    offered = cli("pinned-update")
    assert offered.returncode == 0, offered
    facts = dict(line.split("=", 1) for line in offered.stdout.splitlines())
    token = facts["token"]
    assert facts["installed"] == "26.9.8" and facts["candidate"] == "26.9.9" and facts["arch"] == "mipsle"
    assert not downloads.exists(), "read-only candidate fetched an archive"
    old_executable = target.read_text()
    target.write_text(old_executable + "# benign different installed build with the same version\n")
    modified = cli("pinned-update")
    assert modified.returncode == 0 and f"token={token}" not in modified.stdout, "candidate confirmation must bind the installed binary bytes"
    assert cli("install-pinned", token).returncode != 0 and not downloads.exists()
    target.write_text(old_executable)
    target.chmod(0o775)
    assert cli("pinned-update").returncode != 0 and not downloads.exists(), "a non-owner-writable executable has no version authority"
    target.chmod(0o755)
    assert cli("install-pinned", "0" * 64).returncode != 0 and not downloads.exists()
    tunnels = etc / "tunnels.tsv"
    tunnels.write_text("fixture tunnel\n")
    assert cli("install-pinned", token).returncode != 0 and not downloads.exists()
    tunnels.unlink()
    assert cli("install-pinned", token).returncode == 0
    assert marker.read_text() == "26.9.9\n" and "'Xray 26.9.9'" in target.read_text()
    assert cli("install-pinned", token).returncode != 0
    assert downloads.read_text() == "x"

    # Corrupted download and version-record failure both keep the old binary.
    old_binary = "#!/bin/sh\necho 'Xray 26.9.8'\n"
    target.write_text(old_binary)
    marker.write_text("26.9.8\n")
    good_zip = archive.read_bytes()
    archive.write_bytes(good_zip + b"bad")
    assert cli("install-pinned", token).stdout == "error=checksum_mismatch\n"
    assert target.read_text() == old_binary and marker.read_text() == "26.9.8\n"
    archive.write_bytes(good_zip)

    fake = base / "fake"
    fake.mkdir()
    mv = fake / "mv"
    mv.write_text("#!/bin/sh\ncase \"$2\" in */version.new) exit 1 ;; esac\nexec /usr/bin/mv \"$@\"\n")
    mv.chmod(0o755)
    engine.write_text(engine.read_text().replace("PATH=/opt/bin:", f"PATH={fake}:/opt/bin:", 1))
    failed = cli("install-pinned", token)
    assert failed.stdout == "error=write_failed\n", failed
    assert target.read_text() == old_binary and marker.read_text() == "26.9.8\n"
    assert not (share / "install.pending").exists()
print("XRAY_PINNED_UPDATE=PASS")
