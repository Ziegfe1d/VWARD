#!/usr/bin/env python3
"""Prove the installed resolver status reports capability, never client activation."""
import json
import os
import platform
import shutil
import subprocess
import tempfile
from pathlib import Path

root = Path(__file__).resolve().parents[2]
arch = {"x86_64": "amd64", "aarch64": "arm64"}.get(platform.machine())
if not arch:
    print("VWARD_DNS_FILTER_PRODUCT=SKIP unsupported test host")
    raise SystemExit(0)
with tempfile.TemporaryDirectory(prefix="vward-installed-filter-") as tmp:
    d = Path(tmp)
    target = d / f"opt/share/vward/dns-media/vward-dns-linux-{arch}"
    target.parent.mkdir(parents=True)
    env = os.environ | {
        "JQ": shutil.which("jq"), "VWARD_PROFILE_LIB": "/nonexistent",
        "VWARD_NDMC": str(d / "no-ndmc"), "VWARD_ROOT_PREFIX": str(d),
        "VWARD_RCI_BASE": "http://127.0.0.1:1", "VWARD_CONSOLE_AUTH_CONF": str(d / "auth"),
        "VWARD_CONSOLE_CACHE_DIR": str(d / "cache"), "VWARD_COMPONENT_STATE": str(d / "components"),
        "VWARD_DOH_LAB_BIN": "", "VWARD_DOH_LAB_DIR": "", "VWARD_DNS_BIN": "",
        "VWARD_ADMISSION_LIB": str(root / "components/runtime/lib/vward-runtime-admission.sh"),
        "QUERY_STRING": "action=ads-data&view=resolver", "HTTP_X_VWARD_REQUEST": "console",
        "REQUEST_METHOD": "GET", "CONTENT_TYPE": "application/x-www-form-urlencoded", "CONTENT_LENGTH": "0",
    }

    def cgi(**overrides):
        p = subprocess.run(["sh", str(root / "web/cgi-bin/api.cgi")], env=env | overrides, check=True,
                           input="", capture_output=True, text=True, timeout=16)
        return json.loads(p.stdout.split("\n\n", 1)[1])

    def want(available):
        return {"ok": True, "resolver": "vward-dns", "rules_engine": "domain_rules_v1" if available else None,
                "available": available, "client_path_verified": False, "state": "not_admitted" if available else "unavailable"}

    assert cgi() == want(False), "missing binary did not stay unavailable"
    installed_src = root / f"tools/vward-dns/dist/vward-dns-linux-{arch}"
    shutil.copyfile(installed_src, target)
    target.chmod(0o755)
    assert cgi() == want(True), "shipped resolver must report support but not activation"
    target.chmod(0o775)
    assert cgi() == want(False), "writable binary was executed"
    target.unlink()
    target.symlink_to(installed_src)
    assert cgi() == want(False), "symlink was accepted as an installed authority"
    target.unlink()
    target.write_text("#!/bin/sh\nprintf '%s\\n' domain_rules_v1 extra\n")
    target.chmod(0o755)
    assert cgi() == want(False), "multi-line output incorrectly creates a capability"
    assert cgi(REQUEST_METHOD="POST")["error"] == "method_not_allowed"
    assert cgi(QUERY_STRING="action=doh-service")["error"] == "native_admission_required"
    (d / "auth").write_text("AUTH_ENABLED=1\n")
    assert cgi()["error"] == "auth_required"
print("VWARD_DNS_FILTER_PRODUCT=PASS")
