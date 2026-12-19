#!/usr/bin/env python3
"""Simulate the Panel configuration writer against a fake Keenetic CLI."""

import os
import stat
import subprocess
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
HELPER = ROOT / "components/console/scripts/vward-console-config.sh"

FAKE_NDMC = r"""#!/bin/sh
# Fake ndmc: running-config lives in $CFG; REJECT=1 makes group changes fail,
# LIE=1 accepts a group change without applying it.
CFG="@CFG@"
[ "$1" = -c ] || exit 2
cmd=$2
echo "$cmd" >> "@CFG@.log"
case "$cmd" in
  "show running-config") cat "$CFG"; exit 0 ;;
  "system configuration save") [ -e "@CFG@.nosave" ] && { echo "Core::ConfigurationSaver: error: failed"; exit 0; }; echo "saved"; exit 0 ;;
esac
[ -e "@CFG@.reject" ] && { echo "Command::Base: error: rejected"; exit 0; }
[ -e "@CFG@.lie" ] && { echo "ok"; exit 0; }
set -- $cmd
if [ "$1" = no ]; then shift; mode=del; else mode=add; fi
[ "$1 $2" = "object-group fqdn" ] && { [ "$4" = include ] || [ "$4" = exclude ]; } || { echo "error: unknown command"; exit 1; }
g=$3 k=$4 d=$5
awk -v g="$g" -v k="$k" -v d="$d" -v m="$mode" '
  /^object-group fqdn / {if (cur==g && m=="add" && !done) {print "    " k " " d; done=1} cur=$3; print; next}
  /^!/ {if (cur==g && m=="add" && !done) {print "    " k " " d; done=1} cur=""; print; next}
  cur==g && $1==k && $2==d && m=="del" {next}
  {print}
  END {if (!seen && m=="add" && !done) {}}' "$CFG" > "$CFG.new" && mv "$CFG.new" "$CFG"
echo ok
"""

RUNNING = """interface Wireguard0
!
object-group fqdn domain-list1
    description "Youtube"
    include youtube.com
    exclude music.youtube.com
!
object-group fqdn MyVPN
    include old.example
!
object-group fqdn AdaptiveAuto
    include slow.example
    include other.example
!
"""


def fail(message: str) -> None:
    raise SystemExit(f"FAIL: {message}")


with tempfile.TemporaryDirectory() as tmp:
    tmp = Path(tmp)
    etc = tmp / "etc"; (etc / "route-engine").mkdir(parents=True)
    state = tmp / "state"; state.mkdir()
    (tmp / "root/tmp").mkdir(parents=True)
    cfg = tmp / "running.cfg"; cfg.write_text(RUNNING)
    ndmc = tmp / "ndmc"; ndmc.write_text(FAKE_NDMC.replace("@CFG@", str(cfg))); ndmc.chmod(0o755)
    profile = tmp / "profile.sh"
    profile.write_text("vward_profile_load(){ VWARD_POLICY_GROUP=MyVPN; }\n")
    (etc / "route-engine/categories.tsv").write_text(
        "# id|title|target_group|catalog|enabled\nsteam|Steam|AUTO|@catalogs/steam.domains|1\nadult|18+|AUTO|@catalogs/adult.domains|1\n")
    (etc / "route-engine/force-vpn.conf").write_text("# forced\nkept.example # note\n")
    upd = etc / "update.conf"; upd.write_text("update_enabled=1\nsafe_window_start=03:00\nsafe_window_end=05:00\ncheck_interval_seconds=900\n")
    upd.chmod(0o600)
    (state / "adaptive-persist.txt").write_text("slow.example\nother.example\n")
    (state / "adaptive-domains.txt").write_text("slow.example\nother.example\n")

    env = os.environ | {
        "VWARD_CONSOLE_ETC": str(etc), "VWARD_ROUTE_STATE": str(state),
        "VWARD_CONSOLE_BACKUP_DIR": str(tmp / "backup"), "VWARD_CONSOLE_AUDIT_LOG": str(tmp / "audit.log"),
        "VWARD_ROUTE_CHANGE_LOCK": str(tmp / "change.lock"), "VWARD_NDMC": str(ndmc),
        "VWARD_CONSOLE_EDIT_LOCK": str(tmp / "edit.lock"), "VWARD_CONSOLE_SETTINGS_LOCK": str(tmp / "settings.lock"),
        "VWARD_AGENTS_CONF": str(tmp / "agents.conf"),
        "VWARD_PROFILE_LIB": str(profile), "VWARD_ROOT_PREFIX": str(tmp / "root"),
        "VWARD_CONSOLE_CACHE_DIR": str(tmp / "console-cache"), "VWARD_KCACHE": str(tmp / "keenetic-cache"),
        "VWARD_ADMISSION_LIB": str(ROOT / "components/runtime/lib/vward-runtime-admission.sh"),
        "VWARD_SETTINGS_REGISTRY": str(ROOT / "config/settings/settings-registry.json"),
    }

    def run(*args, expect=None, rc=None):
        r = subprocess.run(["sh", str(HELPER), *args], env=env, text=True, capture_output=True)
        out = r.stdout.strip().splitlines()[-1] if r.stdout.strip() else ""
        if expect is not None and out != expect:
            fail(f"{' '.join(args)}: {out!r} != {expect!r} (rc={r.returncode}, stderr={r.stderr.strip()})")
        if rc is not None and r.returncode != rc:
            fail(f"{' '.join(args)}: rc {r.returncode} != {rc}")
        return out

    def group(name):
        cur, out = None, []
        for line in cfg.read_text().splitlines():
            if line.startswith("object-group fqdn "):
                cur = line.split()[2]
            elif line.startswith("!"):
                cur = None
            elif cur == name and line.split()[:1] == ["include"]:
                out.append(line.split()[1])
        return out

    panel_cache = tmp / "console-cache"
    router_cache = tmp / "keenetic-cache"
    panel_cache.mkdir()
    router_cache.mkdir()
    (panel_cache / "fqdn-counts").write_text("cached")
    (router_cache / "running-config").write_text(RUNNING)
    run("journal", "keep", "7", expect="result=changed", rc=0)
    if (etc / "journal.conf").read_text().strip() != "KEEP_DAYS=7":
        fail("the journal setting must be saved")
    if not (panel_cache / "fqdn-counts").exists() or not (router_cache / "running-config").exists():
        fail("a journal setting must preserve both Keenetic caches")
    if (tmp / "running.cfg.log").exists():
        fail("a journal setting must not call Keenetic")

    # The panel may ask only on/off; native locking and capability admission stay in S91.
    ru_init = tmp / "ru-init"
    ru_calls = tmp / "ru-init.log"
    ru_init.write_text("#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + str(ru_calls) + "\n[ \"$1 $2\" = 'core-ru-wan 0' ]\n")
    env["VWARD_ROUTE_ENGINE_INIT"] = str(ru_init)
    run("ru-wan", "extra", expect="error=invalid_value", rc=64)
    run("ru-wan", "1", expect="error=ru_wan_not_applied", rc=75)
    run("ru-wan", "0", expect="result=changed", rc=0)
    if ru_calls.read_text().splitlines() != ["core-ru-wan 1", "core-ru-wan 0"]:
        fail("RU WAN requested the wrong native operation")
    for args in [
        ("ru-wan-legacy", "apply", "bad", "one.example.ru"),
        ("ru-wan-legacy", "apply", "a" * 64, "*.example.ru"),
    ]:
        run(*args, expect="error=invalid_value", rc=64)
    run("ru-wan-legacy", "review", expect="error=ru_wan_not_applied", rc=75)
    run("ru-wan-legacy", "apply", "a" * 64, "one.example.ru:two.example.ru", expect="error=ru_wan_not_applied", rc=75)
    if ru_calls.read_text().splitlines()[-2:] != [
        "core-ru-wan-legacy review",
        "core-ru-wan-legacy apply " + "a" * 64 + " one.example.ru:two.example.ru",
    ]:
        fail("legacy migration must carry only the exact approval and selected names")
    if (tmp / "running.cfg.log").exists():
        fail("RU WAN must not call native CLI without shared admission")
    for cache in [panel_cache, router_cache]:
        cache.mkdir(exist_ok=True)
    (panel_cache / "fqdn-counts").write_text("cached")
    (router_cache / "running-config").write_text(RUNNING)

    # Route domains: add, idempotent add, remove, invalid input never reaches ndmc.
    run("route-domain", "add", "New.Example", expect="result=changed", rc=0)
    if (panel_cache / "fqdn-counts").exists() or (router_cache / "running-config").exists():
        fail("a route-domain change must invalidate the caches")
    if group("MyVPN") != ["old.example", "new.example"]:
        fail(f"domain not added to the policy group: {group('MyVPN')}")
    if (state / "groups-refresh").read_text().strip() != "0":
        fail("route engine must be told to re-read the groups")
    if "system configuration save" not in (tmp / "running.cfg.log").read_text():
        fail("router configuration must be saved")
    run("route-domain", "add", "new.example", expect="result=unchanged", rc=0)
    run("route-domain", "remove", "old.example", expect="result=changed")
    if group("MyVPN") != ["new.example"]:
        fail("domain not removed from the policy group")
    calls = (tmp / "running.cfg.log").read_text()
    for bad in ("bad..example", "-x.example", "a b.example", "x.example;reboot", "localhost", "1.2.3.4", "x" * 64 + ".example"):
        run("route-domain", "add", bad, expect="error=invalid_domain", rc=64)
    if (tmp / "running.cfg.log").read_text() != calls:
        fail("invalid input must not reach the router CLI")

    # Keenetic rejects the command: error, nothing saved.
    (tmp / "running.cfg.reject").touch()
    run("route-domain", "add", "rejected.example", expect="error=router_rejected", rc=1)
    # The Panel learns which command Keenetic refused, and its answer.
    r = subprocess.run(["sh", str(HELPER), "route-domain", "add", "rejected.example"], env=env, text=True, capture_output=True)
    why = [l for l in r.stdout.splitlines() if l.startswith("reason=")]
    if len(why) != 1 or "object-group fqdn" not in why[0] or "rejected.example" not in why[0]:
        fail(f"a refusal names the command and Keenetic's answer: {r.stdout!r}")
    (tmp / "running.cfg.reject").unlink()
    # Keenetic claims success but the group did not change: verification fails.
    (tmp / "running.cfg.lie").touch()
    run("route-domain", "add", "ghost.example", expect="error=verification_failed", rc=1)
    (tmp / "running.cfg.lie").unlink()
    if "ghost.example" in group("MyVPN") or "rejected.example" in group("MyVPN"):
        fail("failed changes must not stay in the group")
    (tmp / "running.cfg.nosave").touch()
    run("route-domain", "add", "unsaved.example", expect="error=config_save_failed")
    (tmp / "running.cfg.nosave").unlink()

    # The change lock is honoured and released.
    lock = tmp / "change.lock"; lock.mkdir(); (lock / "pid").write_text(f"{os.getpid()}\n")
    run("route-domain", "add", "locked.example", expect="error=route_change_busy", rc=75)
    run("adaptive-dns-auto", "0", expect="error=route_change_busy", rc=75)
    (lock / "pid").unlink(); lock.rmdir()
    if lock.exists():
        fail("change lock must be released")

    dns_auto_off = etc / "route-engine" / "dns-auto.off"
    dns_log = (tmp / "running.cfg.log").read_text()
    run("adaptive-dns-auto", "0", expect="result=changed", rc=0)
    if not dns_auto_off.is_file():
        fail("the DNS auto switch must persist opt-out")
    run("adaptive-dns-auto", "1", expect="result=changed", rc=0)
    if dns_auto_off.exists() or (tmp / "running.cfg.log").read_text() != dns_log:
        fail("the DNS auto switch must clear opt-out without calling Keenetic")

    # Owner 08.11: a setting no routing step reads does not wait for a routing change (its own lock).
    elock = tmp / "edit.lock"; elock.mkdir(); (elock / "pid").write_text(f"{os.getpid()}\n")
    run("agents-mode", "network", "watch", expect="result=changed")
    run("force-vpn", "add", "x.example", expect="error=route_change_busy", rc=75)
    (elock / "pid").unlink(); elock.rmdir()
    slock = tmp / "settings.lock"; slock.mkdir(); (slock / "pid").write_text(f"{os.getpid()}\n")
    run("agents-mode", "network", "act", expect="error=settings_busy", rc=75)
    (slock / "pid").unlink(); slock.rmdir()
    run("agents-mode", "network", "act", expect="result=changed")
    if slock.exists():
        fail("the settings lock must be released")

    # AdaptiveAuto: pin moves the domain to the policy group, remove drops it everywhere.
    run("adaptive", "pin", "slow.example", expect="result=changed")
    if "slow.example" in group("AdaptiveAuto") or "slow.example" not in group("MyVPN"):
        fail("pin must move the domain from AdaptiveAuto to the policy group")
    for f in ("adaptive-persist.txt", "adaptive-domains.txt"):
        if "slow.example" in (state / f).read_text():
            fail(f"pin must drop the domain from {f}")
    run("adaptive", "remove", "other.example", expect="result=changed")
    if group("AdaptiveAuto") or (state / "adaptive-persist.txt").read_text().strip():
        fail("remove must clear AdaptiveAuto and the persist list")
    run("adaptive", "remove", "other.example", expect="result=unchanged")

    # Force VPN list: comments and other entries survive.
    force = etc / "route-engine/force-vpn.conf"
    run("force-vpn", "add", "claude.ai", expect="result=changed")
    run("force-vpn", "add", "claude.ai", expect="result=unchanged")
    run("force-vpn", "remove", "kept.example", expect="result=changed")
    if force.read_text() != "# forced\nclaude.ai\n":
        fail(f"force-vpn list edited incorrectly: {force.read_text()!r}")

    # Domain categories.
    cats = etc / "route-engine/categories.tsv"
    run("domain-category", "adult", "0", expect="result=changed")
    if "adult|18+|AUTO|@catalogs/adult.domains|0" not in cats.read_text() or "steam|Steam|AUTO|@catalogs/steam.domains|1" not in cats.read_text():
        fail("category flag not written")
    run("domain-category", "missing", "1", expect="error=invalid_category")
    run("domain-category", "adult", "2", expect="error=invalid_value")

    # Tunnel guard flag.
    flag = etc / "tunnel-guard.disabled"
    run("tunnel-guard", "0", expect="result=changed")
    if not flag.exists():
        fail("tunnel guard disable flag missing")
    run("tunnel-guard", "1", expect="result=changed")
    if flag.exists():
        fail("tunnel guard disable flag must be removed")
    run("tunnel-guard", "1", "x", expect="error=usage")
    # «Запасной туннель» and «Возвращать на основной»: one value, as the Panel sends them.
    for op in ("tunnel-fallback", "tunnel-return"):
        run(op, "0", expect="result=changed")
        if not (etc / f"{op}.disabled").exists():
            fail(f"{op} 0 wrote no flag")
        run(op, "1", expect="result=changed")
        if (etc / f"{op}.disabled").exists():
            fail(f"{op} 1 left its flag")

    # Wi-Fi config: created on first write, strict values, no shell injection.
    wifi = etc / "wifi-client-guard.conf"
    run("wifi", "ENABLED", "1", expect="result=changed")
    run("wifi", "WEAK_5G_RSSI", "-70", expect="result=changed")
    run("wifi", "WINDOW_SEC", "0086400", expect="error=invalid_value")
    run("wifi", "ENABLED", "1;reboot", expect="error=invalid_value")
    run("wifi", "WEAK_5G_RSSI", "-20", expect="error=invalid_value")
    run("wifi", "AUTO_APPLY", "1", expect="error=invalid_setting")
    run("wifi", "HOME_BRIDGE", "Bridge0", expect="error=invalid_setting")
    if wifi.read_text() != "ENABLED=1\nWEAK_5G_RSSI=-70\n":
        fail(f"wifi config written incorrectly: {wifi.read_text()!r}")

    # Update config: mode is kept, window stays valid for the updater.
    run("update", "safe_window_start", "02:30", expect="result=changed")
    run("update", "safe_window_end", "02:30", expect="error=invalid_window")
    run("update", "safe_window_end", "25:00", expect="error=invalid_value")
    run("update", "check_interval_seconds", "60", expect="error=invalid_value")
    run("update", "manifest_url", "http://evil", expect="error=invalid_setting")
    run("update", "check_interval_seconds", "3600", expect="result=changed")
    if stat.S_IMODE(upd.stat().st_mode) != 0o600:
        fail("update.conf mode must be preserved")
    if upd.read_text() != "update_enabled=1\nsafe_window_start=02:30\nsafe_window_end=05:00\ncheck_interval_seconds=3600\n":
        fail(f"update.conf written incorrectly: {upd.read_text()!r}")

    # One install time: the window opens then and closes an hour later, also across midnight.
    run("update", "install_time", "23:00", expect="result=changed")
    if "safe_window_start=23:00\nsafe_window_end=00:00\n" not in upd.read_text():
        fail(f"install time must set a one-hour window: {upd.read_text()!r}")
    run("update", "install_time", "23:00", expect="result=unchanged")
    run("update", "install_time", "3:00", expect="error=invalid_value")
    run("update", "install_time", "04:00", expect="result=changed")
    if "safe_window_start=04:00\nsafe_window_end=05:00\n" not in upd.read_text():
        fail(f"install time written incorrectly: {upd.read_text()!r}")

    # Internet guard limits: only known keys in their ranges.
    wanp = etc / "wan-guard.conf"
    run("wan-param", "CONFIRM_FAILURES", "5", expect="result=changed")
    run("wan-param", "CONFIRM_FAILURES", "0", expect="error=invalid_value")
    run("wan-param", "RENEW_COOLDOWN", "30", expect="error=invalid_value")
    run("wan-param", "MAX_BOUNCE_DAY", "12", expect="result=changed")
    run("wan-param", "BOOT_GRACE", "10", expect="error=invalid_setting")
    run("wan-param", "CHECK_INTERVAL_MIN", "5", expect="result=changed")
    run("wan-param", "CHECK_INTERVAL_MIN", "3", expect="error=invalid_value")
    guard = (ROOT / "components/wan-guard/scripts/vward-wan-guard.sh").read_text()
    if 'CHECK_INTERVAL_MIN) [ "$WC_VALUE" -ge 1 ]' not in guard or '"$REC_DIR/last_check"' not in guard:
        fail("wan-guard must honour the check interval")
    if wanp.read_text() != "CONFIRM_FAILURES=5\nMAX_BOUNCE_DAY=12\nCHECK_INTERVAL_MIN=5\n":
        fail(f"wan-guard.conf written incorrectly: {wanp.read_text()!r}")

    # Feed: only the branch of a standard URL changes; custom URLs are left alone.
    upd.write_text(upd.read_text() + "manifest_url=https://raw.githubusercontent.com/Owner/Repo/dev/updates/dev/update-manifest.json\n")
    # Channels (owner 2026-11-01): «Стабильная» = main, «Разработка» = dev; beta retired.
    feed_url = "manifest_url=https://raw.githubusercontent.com/Owner/Repo/{}/updates/dev/update-manifest.json"
    run("update-feed", "main", expect="result=changed")
    if feed_url.format("main") not in upd.read_text():
        fail(f"feed switch rewrote the URL wrongly: {upd.read_text()!r}")
    run("update-feed", "main", expect="result=unchanged")
    run("update-feed", "dev", expect="result=changed")
    run("update-feed", "main", expect="result=changed")
    for bad in ("stable", "main ", "beta;dev", "release"):
        run("update-feed", bad, expect="error=invalid_value")
    # An install still on the retired beta branch is understood and can leave it; the
    # rest of update.conf is kept, nothing moves it by itself.
    before = upd.read_text().replace(feed_url.format("main"), feed_url.format("beta"))
    upd.write_text(before)
    run("update-feed", "beta", expect="result=unchanged")
    if upd.read_text() != before:
        fail("a beta install must stay as it is")
    run("update-feed", "dev", expect="result=changed")
    if upd.read_text() != before.replace(feed_url.format("beta"), feed_url.format("dev")):
        fail(f"leaving beta must change only the branch: {upd.read_text()!r}")
    run("update-feed", "beta", expect="result=changed")
    run("update", "apply_window", "any", expect="result=changed")
    run("update", "apply_window", "never", expect="error=invalid_value")
    run("update", "update_method", "files", expect="result=changed")
    run("update", "update_method", "delta", expect="error=invalid_value")
    text = upd.read_text().replace("Owner/Repo/beta", "Owner/Repo/dev")
    upd.write_text(text.replace("https://raw.githubusercontent.com", "https://mirror.example"))
    run("update-feed", "main", expect="error=custom_manifest_url")
    upd.write_text(text)
    # The per-domain switch is independent of the legacy automatic write lock.
    mode = etc / "route-engine/adaptive-per-domain.on"
    legacy = etc / "route-engine/adaptive.disabled"
    rules = (etc / "route-engine/force-vpn.conf").read_bytes()
    native = cfg.read_bytes()
    for previous_disable in (False, True):
        if previous_disable:
            legacy.write_bytes(b"legacy owner choice\n")
            legacy.chmod(0o600)
        run("adaptive-mode", "0", expect="result=unchanged")
        run("adaptive-mode", "1", expect="result=changed")
        if not mode.is_file():
            fail("per-domain mode must have its own marker")
        run("adaptive-mode", "1", expect="result=unchanged")
        run("adaptive-mode", "0", expect="result=changed")
        if mode.exists() or legacy.exists() != previous_disable:
            fail("switching mode changed the legacy lock")
        if previous_disable and (legacy.read_bytes() != b"legacy owner choice\n"
                                 or stat.S_IMODE(legacy.stat().st_mode) != 0o600):
            fail("legacy rollback marker changed")
    if cfg.read_bytes() != native or (etc / "route-engine/force-vpn.conf").read_bytes() != rules:
        fail("switching mode changed existing manual routes")
    legacy.unlink()
    # fix.39 «Реклама и счётчики»: off | sandbox | on (the core reads the files itself).
    run("adaptive-ads", "sandbox", expect="result=changed")
    if not (etc / "route-engine/ads.sandbox").exists():
        fail("the adverts sandbox must create its file")
    run("adaptive-ads", "sandbox", expect="result=unchanged")
    # fix.39.5 «Вкл» (owner 17.11.2026): its own file; sandbox and off leave no trace of it.
    run("adaptive-ads", "on", expect="result=changed")
    if not (etc / "route-engine/ads.on").exists() or (etc / "route-engine/ads.sandbox").exists():
        fail("«Вкл» must leave only ads.on")
    run("adaptive-ads", "on", expect="result=unchanged")
    run("adaptive-ads", "sandbox", expect="result=changed")
    if (etc / "route-engine/ads.on").exists() or not (etc / "route-engine/ads.sandbox").exists():
        fail("back to the sandbox must leave only ads.sandbox")
    run("adaptive-ads", "on", expect="result=changed")
    run("adaptive-ads", "bogus", expect="error=invalid_value")
    run("adaptive-ads", "off", expect="result=changed")
    if (etc / "route-engine/ads.sandbox").exists() or (etc / "route-engine/ads.on").exists():
        fail("the adverts switched off must leave no file")
    run("adaptive-ads", "off", expect="result=unchanged")
    # 16.11.2026 «Обход блокировки по имени»: sandbox by default (no file), off is a file the core reads.
    run("adaptive-dnsblock", "sandbox", expect="result=unchanged")
    run("adaptive-dnsblock", "off", expect="result=changed")
    if not (etc / "route-engine/dnsblock.off").exists():
        fail("«Обход блокировки по имени: выкл» must create its file")
    run("adaptive-dnsblock", "on", expect="error=invalid_value")
    run("adaptive-dnsblock", "sandbox", expect="result=changed")
    if (etc / "route-engine/dnsblock.off").exists():
        fail("the sandbox back on must leave no file")
    run("classifier", "0", expect="result=changed")
    if "CLASSIFIER_ENABLED=0" not in (etc / "route-engine/domain-classifier.conf").read_text() or \
            stat.S_IMODE((etc / "route-engine/domain-classifier.conf").stat().st_mode) != 0o600:
        fail("classifier switch must write a 0600 config")
    run("classifier", "2", expect="error=invalid_value")
    # The tunnel guard's choice by quality and the speed measurement.
    run("tunnel-auto", "enabled", "1", expect="result=changed")
    run("tunnel-auto", "criterion", "ping", expect="result=changed")
    run("tunnel-auto", "speed", "6h", expect="result=changed")
    run("tunnel-auto", "speed", "6h", expect="result=unchanged")
    run("tunnel-auto", "criterion", "fastest", expect="error=invalid_value")
    run("tunnel-auto", "interval", "1", expect="error=invalid_setting")
    if (etc / "tunnel-auto.conf").read_text() != "ENABLED=1\nCRITERION=ping\nSPEED=6h\n":
        fail(f"tunnel-auto.conf: {(etc / 'tunnel-auto.conf').read_text()!r}")
    excluded = etc / "policy-sync/excluded.categories"
    run("ip-category", "youtube", "0", expect="result=changed")
    run("ip-category", "telegram", "0", expect="result=changed")
    run("ip-category", "youtube", "0", expect="result=unchanged")
    run("ip-category", "youtube", "1", expect="result=changed")
    if excluded.read_text() != "telegram\n":
        fail(f"excluded categories: {excluded.read_text()!r}")
    run("ip-category", "../etc/passwd", "0", expect="error=invalid_category")
    if not any((tmp / "backup").glob("update.conf.*")):
        fail("changes must leave a backup")
    audit = (tmp / "audit.log").read_text()
    if "CONSOLE_CONFIG|route-domain add new.example group=MyVPN result=changed" not in audit:
        fail("audit log line missing")
    if list(etc.rglob("*.console.*")):
        fail("temporary files left behind")

    # An update in progress blocks every write.
    (tmp / "root/tmp/vward-update-requested").write_text("x")
    run("wifi", "ENABLED", "0", expect="error=updater_busy", rc=75)
    (tmp / "root/tmp/vward-update-requested").unlink()

    # ---- Through the Panel API ----
    import json
    import shutil

    def api(query, body="", method="GET", helper=HELPER):
        e = env | {"REQUEST_METHOD": method, "QUERY_STRING": query, "CONTENT_TYPE": "application/x-www-form-urlencoded",
                   "CONTENT_LENGTH": str(len(body.encode())), "HTTP_X_VWARD_REQUEST": "console", "JQ": shutil.which("jq"),
                   "VWARD_CONSOLE_CONFIG_BIN": str(helper)}
        r = subprocess.run(["sh", str(ROOT / "web/cgi-bin/api.cgi")], input=body, env=e, text=True, capture_output=True)
        if r.returncode != 0:
            fail(f"api {query}: rc={r.returncode} {r.stderr}")
        return json.loads(r.stdout.split("\n\n", 1)[1])

    data = api("action=config-data")
    if not data.get("ok") or not data.get("writable"):
        fail(f"config-data: {data}")
    route = data["route"]
    if route["force_vpn"] != ["claude.ai"] or route["adaptive"] != [] or route["categories"][1] != {"id": "adult", "title": "18+", "enabled": False}:
        fail(f"config-data route section: {route}")
    if data["tunnel_guard"] != {"enabled": True}:
        fail("config-data tunnel guard")
    if data["wifi"] != {"ENABLED": True, "CONTROL_ENABLED": False, "WINDOW_SEC": 86400, "BAND_SWITCH_WARN": 20, "WEAK_5G_SAMPLE_WARN": 5, "WEAK_5G_RSSI": -70}:
        fail(f"config-data wifi: {data['wifi']}")
    if data["update"] != {"safe_window_start": "04:00", "safe_window_end": "05:00", "check_interval_seconds": 3600, "apply_window": "any", "update_method": "files", "feed": "dev"}:
        fail(f"config-data update: {data['update']}")
    if data["wan_guard"]["params"] != {"CHECK_INTERVAL_MIN": 5, "CONFIRM_FAILURES": 5, "RENEW_COOLDOWN": 600, "BOUNCE_COOLDOWN": 1800, "MAX_RENEW_HOUR": 3, "MAX_BOUNCE_HOUR": 2, "MAX_BOUNCE_DAY": 12}:
        fail(f"config-data wan-guard params: {data['wan_guard']}")

    post = lambda body: api("action=config", body, "POST")
    if post("op=update&target=safe_window_end&value=06%3A15") != {"ok": True, "op": "update", "result": "changed"}:
        fail("percent-encoded time must be accepted")
    if post("op=wifi&target=WEAK_5G_RSSI&value=-72")["result"] != "changed":
        fail("negative RSSI must pass through the API")
    if post("op=force-vpn&action=add&target=Example.ORG")["result"] != "changed" or "example.org" not in (etc / "route-engine/force-vpn.conf").read_text():
        fail("force-vpn add through the API")
    if post("op=route-domain&action=add&target=api.example")["result"] != "changed" or "api.example" not in group("MyVPN"):
        fail("route-domain add through the API")
    for body, err in (
        ("op=tunnel-guard&value=0", "confirmation_required"),
        ("op=wifi&target=CONTROL_ENABLED&value=1", "confirmation_required"),
        ("op=wifi&target=ENABLED&value=1%3Breboot", "invalid_value"),
        ("op=force-vpn&action=add&target=a%20b.example", "invalid_value"),
        ("op=force-vpn&action=add&target=$(reboot).example", "invalid_value"),
        ("op=shell&target=x", "invalid_operation"),
        ("op=wifi&target=ENABLED&value=1&extra=1", "unknown_parameter"),
        ("op=update&target=manifest_url&value=x", "invalid_setting"),
        ("op=route-domain&action=add&target=bad..example", "invalid_domain"),
        ("op=tunnel&target=Wireguard1", "confirmation_required"),
        ("op=update-feed&target=dev", "confirmation_required"),
        ("op=wan-guard&value=0", "confirmation_required"),
        ("op=tunnel&target=a%3Bb&confirm=TUNNEL_SWITCH", "invalid_value"),
    ):
        got = post(body)
        if got.get("error") != err:
            fail(f"{body}: {got} (expected {err})")
    if (etc / "tunnel-guard.disabled").exists():
        fail("tunnel guard must not be disabled without confirmation")
    if post("op=tunnel-guard&value=0&confirm=TUNNEL_GUARD_DISABLE")["result"] != "changed" or not (etc / "tunnel-guard.disabled").exists():
        fail("confirmed tunnel guard disable")
    if post("op=wan-guard&value=0&confirm=WAN_GUARD_DISABLE")["result"] != "changed" or not (etc / "wan-guard.disabled").exists():
        fail("confirmed WAN guard disable")
    if api("action=config-data")["wan_guard"]["enabled"] is not False:
        fail("config-data must report the WAN guard flag")
    if post("op=wan-guard&value=1")["result"] != "changed" or (etc / "wan-guard.disabled").exists():
        fail("WAN guard enable")
    if post("op=wifi&target=CONTROL_ENABLED&value=1&confirm=WIFI_CONTROL_ENABLE")["result"] != "changed":
        fail("confirmed Wi-Fi control enable")
    if api("action=config", "op=wifi", "GET").get("error") != "method_not_allowed":
        fail("config must be POST only")
    if api("action=config-data", "x=1", "POST").get("error") != "method_not_allowed":
        fail("config-data must be GET only")
    if api("action=config", "op=wifi&target=ENABLED&value=0", "POST", tmp / "missing").get("error") != "action_unavailable":
        fail("missing helper must be reported")

    # Keenetic domain lists: domains and exclusions edited, verified, saved;
    # AdaptiveAuto, VWARD's group and missing lists are not touched here.
    def kind(name, k):
        cur, out = None, []
        for line in cfg.read_text().splitlines():
            if line.startswith("object-group fqdn "):
                cur = line.split()[2]
            elif line.startswith("!"):
                cur = None
            elif cur == name and line.split()[:1] == [k]:
                out.append(line.split()[1])
        return out
    run("list-domain", "add", "domain-list1", "YTimg.com", expect="result=changed", rc=0)
    if kind("domain-list1", "include") != ["youtube.com", "ytimg.com"]:
        fail(f"list add: {kind('domain-list1', 'include')}")
    run("list-domain", "add", "domain-list1", "ytimg.com", expect="result=unchanged", rc=0)
    run("list-domain", "remove", "domain-list1", "youtube.com", expect="result=changed")
    run("list-domain", "exclude", "domain-list1", "kids.youtube.com", expect="result=changed")
    run("list-domain", "unexclude", "domain-list1", "music.youtube.com", expect="result=changed")
    if kind("domain-list1", "include") != ["ytimg.com"] or kind("domain-list1", "exclude") != ["kids.youtube.com"]:
        fail(f"list edits: {cfg.read_text()}")
    if "system configuration save" not in (Path(str(cfg) + ".log")).read_text().splitlines()[-1]:
        fail("a list change must be saved in Keenetic")
    for group_name in ("AdaptiveAuto", "MyVPN", "domain-list1;x"):
        run("list-domain", "add", group_name, "a.example", expect="error=invalid_group", rc=64)
    run("list-domain", "add", "domain-list9", "a.example", expect="error=list_not_found")
    run("list-domain", "add", "domain-list1", "bad domain", expect="error=invalid_domain", rc=64)
    if post("op=list-domain&action=add&target=domain-list1&value=api.example")["result"] != "changed" or "api.example" not in kind("domain-list1", "include"):
        fail("list-domain through the API")
    ld = api("action=list-data&name=domain-list1")
    if ld.get("description") != "Youtube" or "api.example" not in ld.get("include", []) or ld.get("exclude") != ["kids.youtube.com"]:
        fail(f"list-data: {ld}")
    if api("action=list-data&name=AdaptiveAuto").get("error") != "invalid_group" or api("action=list-data&name=domain-list9").get("error") != "list_not_found":
        fail("list-data must refuse other groups and missing lists")

    # Where "my domains" go: chosen among the groups routed to the tunnel, pinned in device.conf.
    devconf = tmp / "device.conf"
    devconf.write_text("VWARD_TUNNEL_INTERFACE=Wireguard0\n")
    devconf.chmod(0o600)
    gprofile = tmp / "profile-groups.sh"
    gprofile.write_text(
        "VWARD_DEVICE_CONFIG=${VWARD_DEVICE_CONFIG:-" + str(devconf) + "}\nVWARD_DEVICE_MAP_CACHE=" + str(tmp / "map.cache") + "\n"
        "vward_profile_load(){ VWARD_TUNNEL_INTERFACE=Wireguard0; VWARD_TUNNEL_DEVICE=nwg0;"
        " [ -n \"${VWARD_POLICY_GROUP:-}\" ] || VWARD_POLICY_GROUP=$(awk -F= '$1==\"VWARD_POLICY_GROUP\"{print $2}' \"$VWARD_DEVICE_CONFIG\"); }\n")
    cfg.write_text(cfg.read_text() + "dns-proxy\n    route object-group domain-list1 Wireguard0 auto\n    route object-group MyVPN nwg0 auto\n"
                   "    route object-group AdaptiveAuto Wireguard0 auto\n    route object-group Other ISP auto\n!\n")
    genv = env | {"VWARD_PROFILE_LIB": str(gprofile), "VWARD_DEVICE_CONFIG": str(devconf)}
    def grun(*args):
        r = subprocess.run(["sh", str(HELPER), *args], env=genv, text=True, capture_output=True)
        return r.returncode, (r.stdout.strip().splitlines() or [""])[-1]
    for bad, want in (("Other", (1, "error=group_not_routed")), ("AdaptiveAuto", (64, "error=invalid_value")),
                      ("x;y", (64, "error=invalid_value")), ("missing", (1, "error=group_not_routed"))):
        if grun("policy-group", bad) != want:
            fail(f"policy-group {bad}: {grun('policy-group', bad)}")
    if "VWARD_POLICY_GROUP" in devconf.read_text():
        fail("a refused group must not reach device.conf")
    if grun("policy-group", "domain-list1") != (0, "result=changed") or grun("policy-group", "domain-list1") != (0, "result=unchanged"):
        fail("policy-group domain-list1")
    if devconf.read_text() != "VWARD_TUNNEL_INTERFACE=Wireguard0\nVWARD_POLICY_GROUP=domain-list1\n" or stat.S_IMODE(devconf.stat().st_mode) != 0o600:
        fail(f"device.conf: {devconf.read_text()!r}")
    if grun("policy-group", "MyVPN") != (0, "result=changed") or "VWARD_POLICY_GROUP=MyVPN" not in devconf.read_text():
        fail("a group routed by the tunnel device is a choice too")

print("CONSOLE_CONFIG=PASS")
