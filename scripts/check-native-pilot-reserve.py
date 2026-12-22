#!/usr/bin/env python3
"""Verify the documented Viva rollback reserve with the real updater, offline.

This runs only --dry-run under an empty root. It is not a downgrade, router
probe, a signing tool, or a runnable acceptance installation.
"""
import json
import os
from pathlib import Path
import shutil
import stat
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[1]
UPDATER = ROOT / "components/update-engine/vward-update.sh"
MINI_MANIFEST_BYTES = 262144
RESERVE_VERSION = "0.2.0-rc.2.fix.39.31"
SEED_VERSION = "0.2.0-rc.2.fix.39.30"


class Refused(Exception):
    pass


def regular_file(path, maximum, error):
    p = Path(path)
    try:
        info = p.lstat()
        if not stat.S_ISREG(info.st_mode) or info.st_size < 1 or info.st_size > maximum:
            raise Refused(error)
        return p.resolve(strict=True)
    except OSError:
        raise Refused(error) from None


def write(root, name, data):
    p = root / name
    p.parent.mkdir(parents=True, exist_ok=True)
    p.write_text(data, encoding="utf-8")
    return p


def files(root):
    # Outside the private per-run staging, this fixture must remain byte-exact.
    return {str(p.relative_to(root)): p.read_bytes() for p in root.rglob("*") if p.is_file()}


def execute(m, a):
    manifest = json.loads(m.read_bytes())
    signed = manifest.get("signed") if isinstance(manifest, dict) else None
    if not isinstance(signed, dict) or signed.get("schema") != 1 or signed.get("version") != RESERVE_VERSION:
        raise Refused("wrong_reserve_format_or_version")
    package = signed.get("package")
    sequence = signed.get("sequence")
    update_id = signed.get("update_id")
    if (not isinstance(package, dict) or type(sequence) is not int or sequence < 1 or
            not isinstance(update_id, str) or update_id != "vward-" + RESERVE_VERSION):
        raise Refused("wrong_reserve_identity")

    with tempfile.TemporaryDirectory(prefix="vward-native-reserve.") as d:
        scratch = Path(d)
        prefix = scratch / "device"
        probe_bin = scratch / "bin"
        net_marker = scratch / "unexpected-network"
        probe_bin.mkdir()
        (probe_bin / "curl").write_text(
            "#!/bin/sh\nprintf '%s\\n' blocked > \"$NETWORK_MARKER\"\nexit 9\n", encoding="utf-8")
        (probe_bin / "curl").chmod(0o700)

        etc = prefix / "opt/etc/vward"
        etc.mkdir(parents=True)
        shutil.copyfile(ROOT / "config/updater/update-public.pem", etc / "update-public.pem")
        write(prefix, "opt/etc/vward/update.conf", "update_enabled=1\nchannel=dev\nbarrier_integration_ready=0\n")
        write(prefix, "etc/resolv.conf", "nameserver 192.0.2.53\n")
        write(prefix, "fixture-global-dns", "disabled fixture: no global DNS mutations\n")
        version = write(prefix, "opt/share/vward/VERSION", SEED_VERSION + "\n")
        state = "opt/var/lib/vward/updater/"
        write(prefix, state + "journal.state", "phase=IDLE\n")
        env = {
            "PATH": str(probe_bin) + ":" + os.defpath,
            "LC_ALL": "C",
            "HOME": str(scratch),
            "VWARD_ROOT_PREFIX": str(prefix),
            "VWARD_DRY_RUN_DIR": str(prefix / "tmp" / "vward-updater-dryrun.reserve"),
            "VWARD_TEST_MANIFEST": str(m),
            "VWARD_TEST_PACKAGE": str(a),
            "VWARD_UPDATE_BOOT_ID": "offline-native-pilot",
            "NETWORK_MARKER": str(net_marker),
        }

        def trial():
            before = files(prefix)
            done = subprocess.run(["sh", str(UPDATER), "--dry-run"], cwd=scratch,
                                  env=env, text=True, capture_output=True, timeout=100)
            if net_marker.exists() or files(prefix) != before:
                raise Refused("forbidden_network_or_persistent_change")
            return done

        result = trial()
        if result.returncode == 31 and "structure/signature verification failed" in result.stderr:
            raise Refused("signature_or_manifest_rejected")
        if result.returncode == 31:
            raise Refused("signed_archive_rejected")
        if result.returncode != 0:
            raise Refused(f"updater_preflight_{result.returncode}")
        lines = result.stdout.splitlines()
        if (f"Version: {RESERVE_VERSION}" not in lines or f"Sequence: {sequence}" not in lines or
                "Safety: blocked" not in lines or not any(" /opt/share/vward/VERSION mode=0644" in l for l in lines)):
            raise Refused("unexpected_dry_run_result")

        # An authorized future accept sequence cannot be silently lowered.
        write(prefix, state + "trust.state",
              f"highest_seen_sequence={sequence + 1}\nhighest_seen_update_id=future-fixture\n")
        if trial().returncode != 32:
            raise Refused("older_sequence_not_rejected")

        # The reserve is also not a second 'update' over the installed version.
        (prefix / (state + "trust.state")).unlink()
        version.write_text(RESERVE_VERSION + "\n", encoding="utf-8")
        write(prefix, state + "committed.state",
              f"installed_version={RESERVE_VERSION}\nlast_sequence={sequence}\ninstalled_update_id={update_id}\n")
        if trial().returncode != 10:
            raise Refused("same_installed_version_not_a_noop")

        return {
            "scope": "offline_only",
            "reserve": "verified",
            "version": RESERVE_VERSION,
            "sequence": sequence,
            "archive_sha256": package["sha256"],
            "dry_run_safety": "blocked_by_design",
            "replay_policy": "older_sequence_rejected",
            "same_installed_version": "no_update",
            "files_or_trust_changed": False,
            "network_attempted": False,
            "native_device_readiness": "unverified",
        }


def main():
    if len(sys.argv) != 3:
        print("usage: check-native-pilot-reserve.py SIGNED_V1_MANIFEST FULL_PACKAGE", file=sys.stderr)
        return 2
    try:
        m = regular_file(sys.argv[1], MINI_MANIFEST_BYTES, "manifest_not_a_bounded_regular_file")
        a = regular_file(sys.argv[2], 16777216, "archive_not_a_bounded_regular_file")
        print(json.dumps(execute(m, a), sort_keys=True))
    except Refused as e:
        print(f"reserve_refused={e}", file=sys.stderr)
        return 1
    except (OSError, ValueError, subprocess.SubprocessError):
        print("reserve_refused=invalid_input_or_local_execution", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
