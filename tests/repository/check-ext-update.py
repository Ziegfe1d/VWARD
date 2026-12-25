#!/usr/bin/env python3
"""Updates of other software: the check lists packages with a newer version and
reads the firmware state; a package is installed only from that list, after a
copy of its files and of the opkg database; a check that passed before and
fails after puts the copy back.  System packages need a second confirmation and
are never automatic.  Firmware: only automatic updates and channel."""

import json
import shutil
import os
import subprocess
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
HELPER = ROOT / "components/console/scripts/vward-console-config.sh"
API = (ROOT / "web/cgi-bin/api.cgi").read_text(encoding="utf-8")
HOUSE = (ROOT / "components/runtime/scripts/vward-housekeeping.sh").read_text(encoding="utf-8")


def fail(message: str) -> None:
    raise SystemExit(f"FAIL: {message}")


def write_exec(path: Path, body: str) -> None:
    path.write_text(body)
    path.chmod(0o755)


FW = {"sandboxes": [{"version": "4.03.C.9.0-0", "name": "lts-4.3"}, {"version": "5.01.C.6.0-1", "name": "stable"},
                    {"version": "5.01.C.6.0-1", "name": "preview"}, {"version": "5.02.A.11.0-1", "name": "draft"}],
      "sandbox": "stable", "release": "5.01.C.6.0-1", "title": "5.1.6", "timestamp": "Sep 26 18:07:08",
      "update-available": False, "auto-update-pending": False, "auto-update-enabled": False, "checking": False}

with tempfile.TemporaryDirectory() as tmp:
    tmp = Path(tmp)
    root = tmp / "root"
    for d in ("opt/bin", "opt/lib/opkg/info", "opt/etc/init.d", "tmp"):
        (root / d).mkdir(parents=True)
    # Two packages: adguardhome-go (a service) and curl; the DNS check reads
    # /opt/bin/AdGuardHome, so a broken new AdGuard Home fails it.
    (root / "opt/bin/AdGuardHome").write_text("v0.107.73 good\n")
    (root / "opt/bin/curl-data").write_text("8.15.0\n")
    (root / "opt/lib/opkg/status").write_text("Package: adguardhome-go\nVersion: v0.107.73-1\n\nPackage: curl\nVersion: 8.15.0-2\n\n")
    (root / "opt/lib/opkg/info/adguardhome-go.list").write_text("/opt/bin/AdGuardHome\n")
    write_exec(root / "opt/etc/init.d/S99adguardhome", f'#!/bin/sh\nENABLED=yes\necho "$1" >> "{tmp}/restarts"\n')
    files = {"adguardhome-go": ["/opt/bin/AdGuardHome", "/opt/etc/init.d/S99adguardhome"], "curl": ["/opt/bin/curl-data"]}
    (tmp / "files.json").write_text(json.dumps(files))
    (tmp / "upgradable").write_text("adguardhome-go - v0.107.73-1 - v0.107.74-1\ncurl - 8.15.0-2 - 8.16.0-1\nbusybox - 1.37.0-6 - 1.37.0-7\n")
    (tmp / "new-agh").write_text("v0.107.74 good\n")
    write_exec(tmp / "opkg", f"""#!/usr/bin/env python3
import json, sys
tmp = {str(tmp)!r}; root = {str(root)!r}
a = sys.argv[1:]
open(tmp + "/opkg-calls", "a").write(" ".join(a) + "\\n")
files = json.load(open(tmp + "/files.json"))
if a[0] == "update":
    sys.exit(int(open(tmp + "/update-rc").read()) if __import__("os").path.exists(tmp + "/update-rc") else 0)
if a[0] == "list-upgradable":
    print(open(tmp + "/upgradable").read(), end="")
elif a[0] == "files":
    for f in files.get(a[1], []): print(f)
elif a[:2] == ["upgrade", "--noaction"]:
    if __import__("os").path.exists(tmp + "/noaction-fail"): sys.exit(1)
    for l in open(tmp + "/upgradable"):
        n, old, new = [x.strip() for x in l.split(" - ")]
        if n == a[2]: print(f"Upgrading {{n}} on root from {{old}} to {{new}}...")
    if a[2] == "curl" and __import__("os").path.exists(tmp + "/pull-busybox"):
        print("Upgrading busybox on root from 1.37.0-6 to 1.38.0-5...")
elif a[0] == "upgrade":
    lines = open(tmp + "/upgradable").read().splitlines()
    left = [l for l in lines if l.split(" - ")[0] != a[1]]
    open(tmp + "/upgradable", "w").write("".join(l + "\\n" for l in left))
    if a[1] == "adguardhome-go":
        open(root + "/opt/bin/AdGuardHome", "w").write(open(tmp + "/new-agh").read())
    if a[1] == "curl":
        open(root + "/opt/bin/curl-data", "w").write("8.16.0\\n")
    st = open(root + "/opt/lib/opkg/status").read().replace("v0.107.73-1", "v0.107.74-1") if a[1] == "adguardhome-go" else open(root + "/opt/lib/opkg/status").read()
    open(root + "/opt/lib/opkg/status", "w").write(st)
""")
    bindir = tmp / "bin"; bindir.mkdir()
    write_exec(bindir / "nslookup", f'#!/bin/sh\ngrep -q good "{root}/opt/bin/AdGuardHome"\n')
    write_exec(bindir / "curl", f"""#!/bin/sh
for a do :; done
case "$a" in */rci/) cat "{tmp}/fw.json" ;; --version) echo curl ;; *) exit 7 ;; esac
""")
    (tmp / "fw.json").write_text(json.dumps([{"parse": FW}]))
    write_exec(tmp / "ndmc", f'#!/bin/sh\necho "$2" >> "{tmp}/ndmc-calls"\n')
    (tmp / "profile.sh").write_text("vward_profile_load() { VWARD_DNS_SERVER=127.0.0.1; VWARD_CONSOLE_PORT=; }\n")
    state = tmp / "state"
    env = os.environ | {
        "PATH": f"{bindir}{os.pathsep}{os.environ['PATH']}",
        "VWARD_CONSOLE_ETC": str(tmp / "etc"), "VWARD_CONSOLE_AUDIT_LOG": str(tmp / "audit.log"),
        "VWARD_CONSOLE_BACKUP_DIR": str(tmp / "cbackup"), "VWARD_ROOT_PREFIX": str(root),
        "VWARD_ADMISSION_LIB": str(ROOT / "components/runtime/lib/vward-runtime-admission.sh"),
        "VWARD_PROFILE_LIB": str(tmp / "profile.sh"), "VWARD_OPKG": str(tmp / "opkg"), "VWARD_NDMC": str(tmp / "ndmc"),
        "VWARD_CURL_BIN": str(bindir / "curl"), "VWARD_EXT_ROOT": str(root),
        "VWARD_EXT_UPDATE_STATE": str(state), "VWARD_EXT_UPDATE_BACKUP": str(tmp / "backups"),
        "VWARD_ROUTE_STATE": str(tmp / "route"), "VWARD_NSLOOKUP_BIN": str(bindir / "nslookup"),
        "VWARD_ADS_DNS_GUARD_BIN": str(tmp / "dnsguard"),
        # The agents watch by default (owner 2026-10-18); here the updates agent acts.
        "VWARD_AGENTS_CONF": str(tmp / "agents.conf"),
    }
    (tmp / "agents.conf").write_text("all=act\n")
    # The DNS chain guard: told before AdGuard Home is replaced and after.
    (tmp / "dnsguard").write_text(f'#!/bin/sh\necho "$*" >> "{tmp}/dnsguard.log"\n')
    (tmp / "dnsguard").chmod(0o755)

    def run(*args):
        r = subprocess.run(["sh", str(HELPER), *args], env=env, text=True, capture_output=True)
        return r.returncode, r.stdout.strip().splitlines()

    rc, out = run("ext-check", "now")
    if out[-1:] != ["result=changed"]:
        fail(f"check: {rc} {out}")
    up = (state / "upgradable.tsv").read_text().splitlines()
    if up != ["adguardhome-go\tv0.107.73-1\tv0.107.74-1", "curl\t8.15.0-2\t8.16.0-1", "busybox\t1.37.0-6\t1.37.0-7"]:
        fail(f"upgradable list: {up}")
    fw = json.loads((state / "firmware.json").read_text())
    if fw["title"] != "5.1.6" or fw["channel"] != "stable" or fw["auto_update"] or len(fw["channels"]) != 4:
        fail(f"firmware state: {fw}")

    # Only packages the check found.
    rc, out = run("ext-upgrade", "jq", "manual")
    if out[-1:] != ["error=not_upgradable"]:
        fail(f"a package outside the list must be refused: {out}")
    # A system package needs the second confirmation.
    rc, out = run("ext-upgrade", "busybox", "manual")
    if out[-1:] != ["error=confirmation_required"]:
        fail(f"busybox without confirmation: {out}")

    # #179: the existing generic critical confirmation is not enough for shell replacement.
    old_calls = (tmp / "opkg-calls").read_text()
    rc, out = run("ext-upgrade", "busybox", "critical")
    if out[-1:] != ["error=busybox_recovery_required"] or (tmp / "opkg-calls").read_text() != old_calls:
        fail(f"BusyBox upgrade without a proven independent recovery path must not reach opkg: {out}")

    (tmp / "noaction-fail").touch()
    rc, out = run("ext-upgrade", "curl", "manual")
    if out[-1:] != ["error=package_plan_unverified"] or "upgrade curl" in (tmp / "opkg-calls").read_text().splitlines():
        fail(f"failed dependency plan must not authorize upgrade: {out}")
    (tmp / "noaction-fail").unlink()
    (tmp / "pull-busybox").touch()
    rc, out = run("ext-upgrade", "curl", "manual")
    calls = (tmp / "opkg-calls").read_text().splitlines()
    if out[-1:] != ["error=busybox_recovery_required"] or "upgrade curl" in calls:
        fail(f"dependency upgrade must not replace BusyBox: {out} {calls}")
    (tmp / "pull-busybox").unlink()
    # The refused dependency preview made no backup; remove only test's preview dir.
    for d in (tmp / "backups").iterdir():
        if not (d / "files.list").exists(): shutil.rmtree(d)

    # A good AdGuard Home: installed, service restarted, recorded.
    rc, out = run("ext-upgrade", "adguardhome-go", "manual")
    if out[-1:] != ["result=changed"] or "v0.107.74 good" not in (root / "opt/bin/AdGuardHome").read_text():
        fail(f"good upgrade: {out}")
    if "restart" not in (tmp / "restarts").read_text():
        fail("the AdGuard Home service must be restarted")
    if (tmp / "dnsguard.log").read_text().split("\n")[:2] != ["planned 600", "planned-done"]:
        fail(f"AdGuard Home out of the DNS chain before the update, back after: {(tmp / 'dnsguard.log').read_text()!r}")
    (tmp / "dnsguard.log").write_text("")
    if "v0.107.74-1" not in (root / "opt/lib/opkg/status").read_text():
        fail("status must show the new version")
    hist = (state / "history.tsv").read_text().splitlines()
    if not hist[-1].endswith("\tadguardhome-go\tv0.107.73-1\tv0.107.74-1\tok"):
        fail(f"history: {hist}")
    backups = sorted((tmp / "backups").iterdir())
    listed = (backups[0] / "files.list").read_text().split()
    for want in ("opt/bin/AdGuardHome", "opt/lib/opkg/status", "opt/lib/opkg/info/adguardhome-go.list"):
        if want not in listed:
            fail(f"{want} missing from the copy: {listed}")

    # A broken AdGuard Home: DNS fails, the old files and the old database return.
    (root / "opt/bin/AdGuardHome").write_text("v0.107.73 good\n")
    (root / "opt/lib/opkg/status").write_text("Package: adguardhome-go\nVersion: v0.107.73-1\n\nPackage: curl\nVersion: 8.15.0-2\n\n")
    (tmp / "upgradable").write_text("adguardhome-go - v0.107.73-1 - v0.107.75-1\n")
    (tmp / "new-agh").write_text("v0.107.75 broken\n")
    run("ext-check", "now")
    env["VWARD_EXT_HEALTH_WAIT"] = "0"
    rc, out = run("ext-upgrade", "adguardhome-go", "manual")
    if out[-1:] != ["error=upgrade_rolled_back"]:
        fail(f"broken upgrade must roll back: {out}")
    if (root / "opt/bin/AdGuardHome").read_text() != "v0.107.73 good\n":
        fail("the old AdGuard Home must be back")
    if "v0.107.73-1" not in (root / "opt/lib/opkg/status").read_text():
        fail("the old opkg database must be back")
    if not (state / "history.tsv").read_text().splitlines()[-1].endswith("\trolled_back"):
        fail("a rollback must be recorded")
    if (tmp / "dnsguard.log").read_text().split("\n")[:2] != ["planned 600", "planned-done"]:
        fail(f"a rolled back update gives AdGuard Home back to the chain too: {(tmp / 'dnsguard.log').read_text()!r}")

    # Automatic: AdGuard Home only when switched on, system packages never.
    (tmp / "upgradable").write_text("adguardhome-go - v0.107.73-1 - v0.107.76-1\ncurl - 8.15.0-2 - 8.16.0-1\nbusybox - 1.37.0-6 - 1.37.0-7\n")
    (tmp / "new-agh").write_text("v0.107.76 good\n")
    (tmp / "opkg-calls").write_text("")
    rc, out = run("ext-auto", "agh", "1")
    if out[-1:] != ["result=changed"]:
        fail(f"ext-auto: {out}")
    rc, out = run("ext-daily", "now")
    calls = (tmp / "opkg-calls").read_text().splitlines()
    if "upgrade adguardhome-go" not in calls or any(c in calls for c in ("upgrade curl", "upgrade busybox")):
        fail(f"daily run with AdGuard Home automatic: {calls}")
    run("ext-auto", "entware", "1")
    (tmp / "opkg-calls").write_text("")
    run("ext-daily", "now")
    calls = (tmp / "opkg-calls").read_text().splitlines()
    if "upgrade curl" not in calls or "upgrade busybox" in calls:
        fail(f"daily run with Entware automatic: {calls}")

    # Firmware: Keenetic's own settings through ndmc, then saved.
    rc, out = run("firmware", "auto", "1")
    ndmc = (tmp / "ndmc-calls").read_text().splitlines()
    if out[-1:] != ["result=changed"] or ndmc != ["components auto-update enable", "system configuration save"]:
        fail(f"firmware auto: {out} {ndmc}")
    rc, out = run("firmware", "channel", "stable")
    if out[-1:] != ["result=unchanged"]:
        fail(f"the current channel is unchanged: {out}")
    rc, out = run("firmware", "channel", "draft")
    if (tmp / "ndmc-calls").read_text().splitlines()[-2:] != ["components auto-update channel draft", "system configuration save"]:
        fail("firmware channel")
    rc, out = run("firmware", "channel", "lts-4.3")
    if out[-1:] != ["error=invalid_value"]:
        fail(f"only stable, preview and draft: {out}")

    # Keenetic answers the first check-update with empty fields while it checks:
    # asked again; if it never answers, the installed version from show version.
    env["VWARD_FW_TRY_DELAY"] = "0"
    (tmp / "fw-empty.json").write_text(json.dumps([{"parse": {"sandbox": "", "release": "", "sandboxes": []}}]))
    write_exec(bindir / "curl", f"""#!/bin/sh
for a do :; done
n=$(cat "{tmp}/fw-calls" 2>/dev/null || echo 0); n=$((n + 1)); echo $n > "{tmp}/fw-calls"
case "$a" in
  */rci/) if [ "$n" -ge "$(cat {tmp}/fw-good-from)" ]; then cat "{tmp}/fw.json"; else cat "{tmp}/fw-empty.json"; fi ;;
  */rci/show/version) echo '{{"release":"5.01.C.6.0-1","title":"5.1.6","sandbox":"stable"}}' ;;
  --version) echo curl ;;
  *) exit 7 ;;
esac
""")
    (state / "firmware.json").unlink()
    (tmp / "fw-good-from").write_text("3")
    run("ext-check", "now")
    fw = json.loads((state / "firmware.json").read_text())
    # Three check-updates, then show version for the installed release.
    if fw["title"] != "5.1.6" or fw["update_available"] is not False or int((tmp / "fw-calls").read_text()) != 4:
        fail(f"firmware after retries: {fw}")
    (state / "firmware.json").unlink(); (tmp / "fw-calls").write_text("0")
    (tmp / "fw-good-from").write_text("99")
    run("ext-check", "now")
    fw = json.loads((state / "firmware.json").read_text())
    if fw["release"] != "5.01.C.6.0-1" or fw["update_available"] is not None or fw["channel"] != "stable":
        fail(f"firmware fallback to show version: {fw}")
    # A newer release on offer: check-update names it, the installed one comes from show version
    # (the Panel said «5.1.7 installed» on a 5.1.6 router, a Viva 2026-10-12).
    (tmp / "fw.json").write_text(json.dumps([{"parse": FW | {"release": "5.01.C.7.0-4", "title": "5.1.7", "update-available": True}}]))
    (state / "firmware.json").unlink(); (tmp / "fw-calls").write_text("0"); (tmp / "fw-good-from").write_text("1")
    run("ext-check", "now")
    fw = json.loads((state / "firmware.json").read_text())
    if fw["release"] != "5.01.C.6.0-1" or fw["title"] != "5.1.6" or fw["available"] != {"release": "5.01.C.7.0-4", "title": "5.1.7"} or not fw["update_available"]:
        fail(f"installed and available must not be mixed up: {fw}")

    # The Panel reaches the check through a POST the API accepts.
    helper = tmp / "helper"
    write_exec(helper, f'#!/bin/sh\necho "$@" > "{tmp}/helper-args"\n')
    api_env = os.environ | {"REQUEST_METHOD": "POST", "QUERY_STRING": "action=ext-update-control",
                            "CONTENT_TYPE": "application/x-www-form-urlencoded", "CONTENT_LENGTH": "8",
                            "HTTP_X_VWARD_REQUEST": "console", "VWARD_PROFILE_LIB": "/nonexistent",
                            "VWARD_ADMISSION_LIB": str(ROOT / "components/runtime/lib/vward-runtime-admission.sh"),
                            "VWARD_CONSOLE_CONFIG_BIN": str(helper), "VWARD_CONSOLE_EXT_RUN": str(tmp / "extrun"),
                            "VWARD_EXT_UPDATE_STATE": str(state), "JQ": shutil.which("jq")}
    r = subprocess.run(["sh", str(ROOT / "web/cgi-bin/api.cgi")], input="op=check", env=api_env, text=True, capture_output=True)
    body = json.loads(r.stdout.split("\n\n", 1)[1])
    if body.get("ok") is not True or body.get("started") is not True:
        fail(f"POST ext-update-control: {body}")
    import time
    for _ in range(50):
        meta = tmp / "extrun/run.meta"
        if meta.exists() and "rc=" in meta.read_text():
            break
        time.sleep(0.1)
    if (tmp / "helper-args").read_text().split() != ["ext-check", "now"]:
        fail("the API must start the helper's check")
    request = "op=upgrade&pkg=busybox&confirm=EXT_UPGRADE_CRITICAL"
    api_env["CONTENT_LENGTH"] = str(len(request))
    r = subprocess.run(["sh", str(ROOT / "web/cgi-bin/api.cgi")], input=request, env=api_env, text=True, capture_output=True)
    body = json.loads(r.stdout.split("\n\n", 1)[1])
    if body.get("error") != "busybox_recovery_required" or (tmp / "helper-args").read_text().split() != ["ext-check", "now"]:
        fail(f"unsafe BusyBox POST reached helper: {body}")


# The console: the list comes from the last check, a test firmware channel and a
# system package need a confirmation, the daily run starts from housekeeping.
for marker in ('ACTION" = ext-update-data', 'ACTION" = ext-update-control', 'REQUIRED=FIRMWARE_CHANNEL_TEST',
               "EXT_UPGRADE_CRITICAL", 'run_detached "$EXT_RUN_DIR" ext_update_busy'):
    if marker not in API:
        fail(f"API marker missing: {marker}")
if '"$BACKUP_HELPER" "$EXT_OP" now' not in HOUSE:
    fail("housekeeping must start the daily check")

# «Проверить всё» on «Обновления» checks VWARD too (it checked only Entware and the firmware).
_js = (ROOT / "web/assets/vward-console.js").read_text()
if "allCheckBtn()" not in _js or "a === 'all-check') extOp('check').then(() => updateOp('check'))" not in _js:
    raise SystemExit("EXT_UPDATE=FAIL: «Проверить всё» must check VWARD as well")
# «Пакеты Entware» (owner 13.11.2026): the state, the packages VWARD needs (install.sh's own list) with their
# versions, «Действия» apart from «Настройки». The router's answer is run on an opkg database copy.
import re as _re, os as _os, shutil as _sh, subprocess as _sp, tempfile as _tf, json as _js
_inst = _re.search(r"^PACKAGES='([^']*)'", (ROOT / "install.sh").read_text(), _re.M).group(1)
_want = [p.split(":")[0] for p in _inst.split()]
_api = (ROOT / "web/cgi-bin/api.cgi").read_text(encoding="utf-8")
_m = _re.search(r'--arg vward_pkgs "([^"]*)"', _api)
if not _m or _m.group(1).split() != _want:
    raise SystemExit(f"EXT_UPDATE=FAIL: RED: the router's list of VWARD's packages is install.sh's: {_m and _m.group(1)} / {_want}")
if _sh.which("jq"):
    with _tf.TemporaryDirectory() as _t:
        _st = Path(_t) / "status"; _st.write_text("Package: jq\nVersion: 1.8.1-1\n\nPackage: curl\nVersion: 8.11.0-1\n\nPackage: nano\nVersion: 8.2-1\n")
        _e = _os.environ | {"REQUEST_METHOD": "GET", "QUERY_STRING": "action=ext-update-data", "VWARD_OPKG_STATUS": str(_st), "JQ": _sh.which("jq"),
                            "VWARD_PROFILE_LIB": str(Path(_t) / "none"), "VWARD_ROOT_PREFIX": _t, "VWARD_EXT_STATE": str(Path(_t) / "ext")}
        _o = _sp.run(["sh", str(ROOT / "web/cgi-bin/api.cgi")], env=_e, capture_output=True, text=True).stdout.split("\n\n", 1)[-1]
        _d = _js.loads(_o)
        _v = {p["name"]: p["installed"] for p in _d.get("vward", [])}
        if list(_v) != _want or _v["jq"] != "1.8.1-1" or _v["curl"] != "8.11.0-1" or _v["cron"] is not None or _d.get("installed_count") != 3:
            raise SystemExit(f"EXT_UPDATE=FAIL: RED: VWARD's packages with their versions: {_v} {_d.get('installed_count')}")
# #179: compare the actually executed Entware binary, not the SSH greeting or package DB alone.
if _sh.which("busybox"):
    with _tf.TemporaryDirectory() as _t:
        _root = Path(_t); (_root / "opt/bin").mkdir(parents=True)
        _bb = _root / "opt/bin/busybox"; _sh.copy2(_sh.which("busybox"), _bb); _bb.chmod(0o755)
        (_root / "opt/bin/sh").symlink_to("busybox")
        _actual = _sp.check_output([str(_bb), "--help"], text=True).splitlines()[0].split()[1].lstrip("v")
        _db = _root / "status"; _db.write_text("Package: busybox\nVersion: 9.99.0-5\nStatus: install hold installed\n\n")
        _e = _os.environ | {"REQUEST_METHOD": "GET", "QUERY_STRING": "action=ext-update-data", "VWARD_OPKG_STATUS": str(_db), "JQ": _sh.which("jq"), "VWARD_PROFILE_LIB": str(_root / "none"), "VWARD_ROOT_PREFIX": _t, "VWARD_EXT_STATE": str(_root / "ext")}
        def _readbb():
            _out = _sp.run(["sh", str(ROOT / "web/cgi-bin/api.cgi")], env=_e, capture_output=True, text=True, timeout=10).stdout.split("\n\n", 1)[-1]
            return _js.loads(_out).get("busybox")
        _b = _readbb()
        if not _b or _b.get("state") != "mismatch" or _b.get("actual") != _actual or _b.get("package") != "9.99.0-5" or _b.get("held") is not True: fail(f"BusyBox actual/OPKG mismatch not reported: {_b}")
        _db.write_text(f"Package: busybox\nVersion: {_actual}-6\nStatus: install hold installed\n\n")
        _b = _readbb()
        if _b.get("state") != "version_match" or _b.get("held") is not True: fail(f"matching upstream version: {_b}")
        import hashlib
        if _b.get("sha256") != hashlib.sha256(_bb.read_bytes()).hexdigest() or _b.get("shell_ok") is not True: fail(f"binary and shell check: {_b}")
        _bb.chmod(0o777)
        if _readbb().get("actual") is not None: fail("replaceable executable invoked")
        _bb.chmod(0o755)

        _db.write_text(f"Package: busybox\nVersion: {_actual}-6\nStatus: install ok installed\n\n")
        _b = _readbb()
        if _b.get("held") is not False or _b.get("state") != "version_match": fail(f"not-held status: {_b}")
        _db.write_text(f"Package: busybox\nVersion: {_actual}-6\nVersion: 9.99.0-5\nStatus: install hold installed\n\n")
        if _readbb().get("state") != "unverified": fail("ambiguous package version accepted")
        _db.write_text(f"Package: busybox\nVersion: {_actual}-6\nStatus: install hold installed\n\n")
        _bb.write_text("#!/bin/sh\nexit 139\n"); _bb.chmod(0o755)
        _b = _readbb()
        if _b.get("state") != "unverified" or _b.get("actual") is not None: fail(f"crashed binary must not be reported healthy: {_b}")
        if not _db.read_text().endswith("Status: install hold installed\n\n"): fail("read-only BusyBox check modified package state")
_js_src = (ROOT / "web/assets/vward-console.js").read_text(encoding="utf-8")
_pg = _js_src[_js_src.index("  'u-opkg'() {"):_js_src.index("  'u-vward'() {")]
for _need in ("panel('Пакеты VWARD'", "panel('Действия', '<div class=\"panel-actions\">' + extCheckBtn('Проверить обновления')", "['Проверено',", "['Обновления',"):
    if _need not in _pg:
        raise SystemExit(f"EXT_UPDATE=FAIL: «Пакеты Entware» lacks {_need!r}")
print("EXT_UPDATE=PASS")
