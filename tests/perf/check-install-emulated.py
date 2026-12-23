#!/usr/bin/env python3
"""install.sh, end to end, on an emulated clean router.

The router (tests/perf/emulator/build-rootfs-clean.sh) has Entware on a USB
drive and one VPN connection in Keenetic, nothing else.  GitHub is a copy of
this repository with a release signed by a one-time key.

  1. install --yes: missing packages come from opkg, the signed package is
     installed by the Update Engine, AdaptiveAuto is created and routed to the
     VPN, cron has VWARD's jobs, the Panel answers; legacy AdGuard Home integration is off without
     AdGuard Home, independent VWARD DNS remains available.  A second run says VWARD is already installed.  --uninstall
     removes the program and its cron lines, keeps the settings in a backup
     and takes AdaptiveAuto out of Keenetic again.
  2. a package that does not match its signature: nothing is left behind.
  3. two VPN connections, none connected or routed: the installer asks nothing,
     takes the first and says where the Panel changes it.
  4. --check changes nothing.
  5. KeeneticOS 4 is refused.
  6. KeeneticOS 5.0, AdGuard Home present, two VPN connections: the installer takes
     one by itself (routed, else connected, else the first); VWARD routes through it and «Реклама» stays on;
     AdGuard Home's own DNS server in Keenetic stays. After --uninstall the same router installs again.
  7. A reformatted USB drive: :65053 and dns-override ownership is not proven.
     They remain byte-identical; only a genuinely absent AdaptiveAuto may be created.
  8. A router with manual lists, an existing AdaptiveAuto on another VPN, subnet
     and DoH: all native config is preserved both on success and a failed install.
  9. Missing local engine state never proves a native tunnel is dead. Existing
     routes and DNS are kept, including ordered multiple routes, failure rollback
     and the only-old-tunnel case.

Needs root (chroot, mknod, mount) and busybox, jq, openssl, cc.
"""
import hashlib
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import time
from pathlib import Path

REPO = Path(__file__).resolve().parents[2]
BUILD = REPO / "tests/perf/emulator/build-rootfs-clean.sh"
PATH_ENV = "/opt/bin:/opt/sbin:/usr/sbin:/usr/bin:/sbin:/bin"
VERSION = (REPO / "VERSION").read_text().strip()


def fail(message):
    raise SystemExit(f"INSTALL_EMULATED=FAIL: {message}")


def sh(root, command, timeout=300):
    return subprocess.run(["env", "-i", f"PATH={PATH_ENV}", "HOME=/root",
                           "chroot", str(root), "/bin/sh", "-c", command],
                          stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, timeout=timeout)


def read(path):
    return path.read_text() if path.exists() else ""


def seed_native(root, config):
    """Separate running/startup images. Independent fake RCI uses running."""
    if not config.startswith("! $$$ Model:"):
        config = "! $$$ Model: Emulated\n! $$$ Agent: Fixture\n! $$$ Version: 5.1.6\n" + config
    if not config.rstrip().endswith("!"):
        config = config.rstrip() + "\n!\n"
    (root / "emu/running-config").write_text(config)
    (root / "emu/startup-config").write_text(config)
    return config


def native_preserved(root, before, label):
    changes = read(root / "emu/ndmc-changes.log").splitlines()
    if changes or read(root / "emu/running-config") != before or read(root / "emu/startup-config") != before:
        fail(f"{label}: foreign native configuration changed: {changes}")


def native_created(root, before, tunnel):
    want = ["object-group fqdn AdaptiveAuto", f"dns-proxy route object-group AdaptiveAuto {tunnel} auto", "system configuration save"]
    changes = read(root / "emu/ndmc-changes.log").splitlines()
    expected = before.replace("dns-proxy\n", "object-group fqdn AdaptiveAuto\n!\ndns-proxy\n", 1).replace(
        "dns-proxy\n", f"dns-proxy\n    route object-group AdaptiveAuto {tunnel} auto\n", 1)
    if changes != want or read(root / "emu/running-config") != expected or read(root / "emu/startup-config") != expected:
        fail(f"new AdaptiveAuto must have exactly the three owned writes and independently persisted image: {changes}")


def sign_release(work):
    """A release of this tree signed with a one-time key, as the pipeline signs it."""
    priv, pub = work / "private.pem", work / "public.pem"
    subprocess.run(["openssl", "genpkey", "-algorithm", "ED25519", "-out", str(priv)], check=True,
                   stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    subprocess.run(["openssl", "pkey", "-in", str(priv), "-pubout", "-out", str(pub)], check=True,
                   stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    release = work / "release"
    env = os.environ | {"VWARD_SIGNING_KEY_FILE": str(priv), "VWARD_REHEARSAL_PUBLIC_KEY": str(pub)}
    r = subprocess.run([str(REPO / "scripts/prepare-dev-release.sh"), str(release), "2026099901", "0.1.9-beta"],
                       env=env, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    if r.returncode != 0:
        fail(f"prepare-dev-release.sh failed:\n{r.stdout}")
    return pub, release / "update-manifest.json", release / f"candidate/vward-{VERSION}.tar.gz", release / "v2"


def build(work, name, release, tamper=False):
    root = work / name
    subprocess.run([str(BUILD), str(root)], check=True, stdout=subprocess.DEVNULL)
    pub, manifest, package, signed_v2 = release
    repo = root / "emu/repo"
    shutil.copy(pub, repo / "config/updater/update-public.pem")
    (repo / "updates/dev/packages").mkdir(parents=True, exist_ok=True)
    shutil.copy(manifest, repo / "updates/dev/update-manifest.json")
    v2=repo / "updates/dev/v2"
    v2.mkdir(parents=True,exist_ok=True)
    shutil.copy(signed_v2 / "manifest.json",v2 / "manifest.json")
    shutil.copytree(signed_v2 / "files",v2 / "files",dirs_exist_ok=True)
    target = repo / f"updates/dev/packages/vward-{VERSION}.tar.gz"
    shutil.copy(package, target)
    if tamper:
        with open(target, "r+b") as f:
            f.seek(100)
            b = f.read(1)
            f.seek(100)
            f.write(bytes([b[0] ^ 1]))
        # The updater may safely fall back to independently verified v2 files.
        # Corrupt one required signed runtime blob too to prove BOTH fail.
        frame=json.loads((v2/"manifest.json").read_text())
        row=next(x for x in frame["signed"]["files"] if x["target"]=="/opt/share/vward/VERSION")
        blob=v2/"files"/row["sha256"]
        blob.write_bytes(blob.read_bytes()+b"tamper")
    # SHA256SUMS as the repository would have it with this key.
    lines = []
    for line in read(repo / "SHA256SUMS").splitlines():
        digest, path = line.split(None, 1)
        p = repo / path.strip()
        if p.is_file():
            digest = hashlib.sha256(p.read_bytes()).hexdigest()
        lines.append(f"{digest}  {path.strip()}")
    (repo / "SHA256SUMS").write_text("\n".join(lines) + "\n")
    subprocess.run(["mount", "-t", "proc", "proc", str(root / "proc")], check=True)
    subprocess.run(["mount", "--bind", str(root / "opt"), str(root / "opt")], check=True)
    return root


def teardown(root):
    for entry in Path("/proc").glob("[0-9]*"):
        try:
            if Path(os.readlink(entry / "root")) == root:
                os.kill(int(entry.name), 9)
        except OSError:
            continue
    time.sleep(0.3)
    subprocess.run(["umount", str(root / "opt")])
    subprocess.run(["umount", str(root / "proc")])


def crontab(root):
    return read(root / "opt/var/spool/cron/crontabs/root")


def untouched(root, label):
    for p in ("opt/share/vward", "opt/etc/vward", "opt/lib/vward", "opt/var/lib/vward", "opt/bin/vward-route-engine.sh",
              "opt/etc/init.d/S91vward-route-engine"):
        if (root / p).exists():
            fail(f"{label}: {p} was left behind")
    if "vward" in crontab(root).lower():
        fail(f"{label}: cron still has VWARD lines:\n{crontab(root)}")
    changes = read(root / "emu/ndmc-changes.log")
    if "AdaptiveAuto" in changes.replace("no object-group fqdn AdaptiveAuto", "").replace("dns-proxy no route object-group AdaptiveAuto", ""):
        if "no object-group fqdn AdaptiveAuto" not in changes:
            fail(f"{label}: AdaptiveAuto was created and not removed:\n{changes}")


def part1_install_uninstall(work, release):
    root = build(work, "clean1", release)
    try:
        before_config = read(root / "emu/running-config")
        r = sh(root, "sh /emu/repo/install.sh --yes")
        out = r.stdout
        if r.returncode != 0 or "[ PASS ] VWARD установлен" not in out:
            fail(f"install failed:\n{out}")
        for text in ("KeeneticOS 5.1.6", "VPN: Wireguard1", "VWARD DNS доступен без AdGuard Home", "подпись и все файлы проверены",
                     "создан новый список AdaptiveAuto и его маршрут", "Панель VWARD отвечает", "Панель VWARD: http://192.0.2.1:8088"):
            if text not in out:
                fail(f"install output lacks {text!r}:\n{out}")
        installed = read(root / "emu/opkg-installed.log").split()
        for p in ("jq", "openssl-util", "tcpdump", "lighttpd", "lighttpd-mod-cgi", "lighttpd-mod-setenv", "ca-bundle"):
            if p not in installed:
                fail(f"opkg did not install {p}: {installed}")
        if "curl" in installed or "cron" in installed:
            fail(f"packages already there were installed again: {installed}")
        if read(root / "opt/share/vward/VERSION").strip() != VERSION:
            fail("VERSION is not the signed release")
        committed = read(root / "opt/var/lib/vward/updater/committed.state")
        if f"installed_version={VERSION}" not in committed or "last_sequence=2026099901" not in committed:
            fail(f"the Update Engine did not commit the install:\n{committed}")
        # "current" is an absolute symlink in the router. Resolving it on
        # the CI host checks /opt on the runner, not on this router.
        receipt = sh(root, "cmp /opt/share/vward/updater/current/engine-release-manifest.json "
                     "/emu/repo/updates/dev/v2/manifest.json")
        if receipt.returncode:
            fail(f"cold install did not establish the exact signed engine receipt:\n{receipt.stdout}")
        dconf = root / "opt/etc/vward/device.conf"
        if read(dconf).strip() != "VWARD_TUNNEL_INTERFACE=Wireguard1" or oct(dconf.stat().st_mode & 0o777) != "0o600":
            fail(f"device.conf: {read(dconf)!r} {oct(dconf.stat().st_mode)}")
        if not (root / "opt/etc/vward/components/ads-privacy-guard.disabled").exists():
            fail("Legacy AGH integration must be off without AdGuard Home")
        native_created(root, before_config, "Wireguard1")
        cron = crontab(root)
        for marker in ("vward-route-engine", "S92vward-runtime", "vward-wan-guard.sh", "vward-tunnel-health.sh", "VWARD_SMART_UPDATER"):
            if marker not in cron:
                fail(f"cron lacks {marker}:\n{cron}")
        if not re.search(r"^\d+$", read(root / "opt/var/run/vward-console-lighttpd.pid").strip()):
            fail("the Panel is not running")

        again = sh(root, "sh /emu/repo/install.sh --yes")
        if again.returncode != 0 or "VWARD уже установлен" not in again.stdout:
            fail(f"a second run must only say it is installed:\n{again.stdout}")
        direct = sh(root, "/opt/share/vward/updater/current/vward-update.sh --install")
        if direct.returncode == 0:
            fail("the engine must refuse --install over an installation")

        (root / "emu/ndmc-changes.log").write_text("")
        un = sh(root, "sh /emu/repo/install.sh --uninstall --yes")
        if un.returncode != 0 or "[ PASS ] VWARD удалён" not in un.stdout:
            fail(f"uninstall failed:\n{un.stdout}")
        for p in ("opt/share/vward", "opt/etc/vward", "opt/bin/vward-route-engine.sh", "opt/etc/init.d/S93vward-console",
                  "opt/share/vward/console/www/cgi-bin/api.cgi"):
            if (root / p).exists():
                fail(f"uninstall left {p}")
        if "vward" in crontab(root).lower():
            fail(f"uninstall left cron lines:\n{crontab(root)}")
        backups = list((root / "opt/var/backups/vward").glob("uninstall-*/etc/device.conf"))
        if not backups:
            fail("settings were not kept in a backup")
        changes = read(root / "emu/ndmc-changes.log").splitlines()
        if changes != ["dns-proxy no route object-group AdaptiveAuto Wireguard1", "no object-group fqdn AdaptiveAuto", "system configuration save"]:
            fail(f"uninstall Keenetic changes: {changes}")
        if read(root / "emu/running-config") != before_config or read(root / "emu/startup-config") != before_config:
            fail("uninstall did not restore original native image")
        if not (root / "opt/bin/jq").exists():
            fail("Entware packages must stay")
        print("ok - clean router: install, second run, uninstall")
    finally:
        teardown(root)


def part2_bad_package(work, release):
    root = build(work, "clean2", release, tamper=True)
    try:
        before = crontab(root)
        r = sh(root, "sh /emu/repo/install.sh --yes")
        if r.returncode == 0 or "сборка не установилась" not in r.stdout or "Возврат завершён" not in r.stdout:
            fail(f"a tampered package must stop the install:\n{r.stdout}")
        untouched(root, "tampered package")
        if crontab(root) != before:
            fail("cron changed")
        if read(root / "emu/ndmc-changes.log"):
            fail(f"Keenetic was changed: {read(root / 'emu/ndmc-changes.log')}")
        print("ok - a package that does not match its signature leaves nothing behind")
    finally:
        teardown(root)


def part3_two_vpns(work, release):
    root = build(work, "clean3", release)
    try:
        before_config = read(root / "emu/running-config")
        ifs = json.loads(read(root / "emu/rci-interface.json"))
        ifs["OpenVPN0"] = {"type": "OpenVPN", "security-level": "public", "description": "Work"}
        (root / "emu/rci-interface.json").write_text(json.dumps(ifs))
        curl = root / "opt/bin/curl"
        curl.write_text(read(curl).replace("s/Wireguard1/nwg1/", "s/Wireguard1/nwg1/;s/OpenVPN0/ovpn_br0/"))
        (root / "sys/class/net/ovpn_br0").mkdir()
        (root / "sys/class/net/ovpn_br0/tun_flags").write_text("0x1002\n")
        r = sh(root, "sh /emu/repo/install.sh --yes")
        if r.returncode != 0 or "[ PASS ] VWARD установлен" not in r.stdout or "VPN: Wireguard1 (из 2; сменить: Панель VWARD" not in r.stdout:
            fail(f"two VPNs: the first is taken without a question:\n{r.stdout}")
        if "Номер VPN" in r.stdout:
            fail(f"the installer must not ask for the VPN:\n{r.stdout}")
        native_created(root, before_config, "Wireguard1")
        print("ok - two VPN connections: the first is taken, only its own new list created")
    finally:
        teardown(root)


def part4_check(work, release):
    root = build(work, "clean4", release)
    try:
        r = sh(root, "sh /emu/repo/install.sh --check")
        if r.returncode != 0 or "роутер готов к установке" not in r.stdout or "Нужно поставить" not in r.stdout:
            fail(f"--check:\n{r.stdout}")
        untouched(root, "--check")
        if read(root / "emu/opkg-installed.log"):
            fail("--check installed packages")
        print("ok - --check changes nothing")
    finally:
        teardown(root)


def part5_old_firmware(work, release):
    root = build(work, "clean5", release)
    try:
        (root / "emu/version").write_text("4.3.2\n")
        r = sh(root, "sh /emu/repo/install.sh --check")
        if r.returncode == 0 or "KeeneticOS 4.3.2: VWARD работает с KeeneticOS 5.0" not in r.stdout:
            fail(f"KeeneticOS 4 must be refused:\n{r.stdout}")
        untouched(root, "old firmware")
        print("ok - KeeneticOS 4 is refused and nothing changes")
    finally:
        teardown(root)


def on_terminal(root, command, answers, timeout=600):
    """COMMAND in the chroot with a real terminal (/dev/tty) that types ANSWERS."""
    tty = root / "dev/tty"
    if not tty.exists():
        subprocess.run(["mknod", "-m", "666", str(tty), "c", "5", "0"], check=True)
    inner = f"env -i PATH={PATH_ENV} HOME=/root chroot {root} /bin/sh -c '{command}'"
    return subprocess.run(["script", "-qec", inner, "/dev/null"], input=answers, stdout=subprocess.PIPE,
                          stderr=subprocess.STDOUT, text=True, timeout=timeout)


def part6_choice_agh_reinstall(work, release):
    root = build(work, "clean6", release)
    try:
        (root / "emu/version").write_text("5.0.8\n")
        ifs = json.loads(read(root / "emu/rci-interface.json"))
        ifs["OpenVPN0"] = {"type": "OpenVPN", "security-level": "public", "description": "Work", "connected": "yes"}
        (root / "emu/rci-interface.json").write_text(json.dumps(ifs))
        curl = root / "opt/bin/curl"
        curl.write_text(read(curl).replace("s/Wireguard1/nwg1/", "s/Wireguard1/nwg1/;s/OpenVPN0/ovpn_br0/"))
        (root / "sys/class/net/ovpn_br0").mkdir()
        (root / "sys/class/net/ovpn_br0/tun_flags").write_text("0x1002\n")
        (root / "opt/etc/AdGuardHome").mkdir(parents=True)
        (root / "opt/etc/AdGuardHome/AdGuardHome.yaml").write_text("http:\n  address: 127.0.0.1:3000\n")
        before_config = seed_native(root, read(root / "emu/running-config") + "ip name-server 192.0.2.1:65053\n")
        # Enter: install (no question about packages or the VPN).
        r = on_terminal(root, "sh /emu/repo/install.sh", "\n")
        out = r.stdout.replace("\r", "")
        m = re.search(r"VPN: (\S+) \(из 2;", out)
        if r.returncode != 0 or "[ PASS ] VWARD установлен" not in out or not m or "Номер VPN" in out:
            fail(f"install on a terminal, the VPN taken without a question, failed:\n{out}")
        chosen = m.group(1)
        for text in ("KeeneticOS 5.0.8", "AdGuard Home найден", f"VPN: {chosen}", "создан новый список AdaptiveAuto и его маршрут"):
            if text not in out:
                fail(f"install output lacks {text!r}:\n{out}")
        if read(root / "opt/etc/vward/device.conf").strip() != f"VWARD_TUNNEL_INTERFACE={chosen}":
            fail(f"device.conf: {read(root / 'opt/etc/vward/device.conf')!r}")
        native_created(root, before_config, chosen)
        if (root / "opt/etc/vward/components/ads-privacy-guard.disabled").exists():
            fail("with AdGuard Home legacy integration marker is not forced off")
        if "name-server" in read(root / "emu/ndmc-changes.log"):
            fail(f"AdGuard Home is here: its DNS server in Keenetic stays:\n{read(root / 'emu/ndmc-changes.log')}")
        un = sh(root, "sh /emu/repo/install.sh --uninstall --yes")
        if un.returncode != 0 or "[ PASS ] VWARD удалён" not in un.stdout:
            fail(f"uninstall failed:\n{un.stdout}")
        if not (root / "opt/etc/init.d/S90crond").exists():
            fail("uninstall must keep S90crond: cron is shared and still running")
        again = on_terminal(root, "sh /emu/repo/install.sh", "\n")
        out = again.stdout.replace("\r", "")
        if again.returncode != 0 or "[ PASS ] VWARD установлен" not in out or read(root / "opt/share/vward/VERSION").strip() != VERSION:
            fail(f"a reinstall after uninstall failed:\n{out}")
        if not re.search(r"^\d+$", read(root / "opt/var/run/vward-console-lighttpd.pid").strip()):
            fail("the Panel is not running after the reinstall")
        print("ok - KeeneticOS 5.0, AdGuard Home, the connected VPN taken; uninstall and install again")
    finally:
        teardown(root)


def part7_reformatted_drive(work, release):
    root = build(work, "clean7", release)
    try:
        before = seed_native(root, read(root / "emu/running-config") + "ip name-server 192.0.2.1:65053\nip name-server 192.0.2.2:65053 example.test\nopkg dns-override\n")
        chk = sh(root, "sh /emu/repo/install.sh --check")
        if "Их принадлежность не подтверждена" not in chk.stdout or chk.returncode != 0:
            fail(f"--check must warn that DNS ownership is unconfirmed:\n{chk.stdout}")
        native_preserved(root, before, "--check")
        r = sh(root, "sh /emu/repo/install.sh --yes")
        if r.returncode != 0 or "[ PASS ] VWARD установлен" not in r.stdout:
            fail(f"install failed:\n{r.stdout}")
        native_created(root, before, "Wireguard1")
        print("ok - reformatted drive: both DNS rows and dns-override preserved; only new owned list created")
    finally:
        teardown(root)


LIVED_CONFIG = """system
    hostname Keenetic
!
interface Wireguard1
    description "My VPN"
!
interface OpenVPN0
    description "Old VPN"
!
object-group fqdn YouTube
    include youtube.com
    include googlevideo.com
!
object-group fqdn Discord
    include discord.com
!
object-group fqdn AdaptiveAuto
    include chatgpt.com
    include old.example.com
!
dns-proxy
    route object-group YouTube Wireguard1 auto
    route object-group Discord Wireguard1 auto
    route object-group AdaptiveAuto OpenVPN0 auto reject
    https upstream https://dns.example/dns-query domain chatgpt.com
!
ip route 8.8.8.0 255.255.255.0 Wireguard1 auto
"""


def part8_lived_router(work, release):
    root = build(work, "clean8", release)
    try:
        ifs = json.loads(read(root / "emu/rci-interface.json"))
        ifs["OpenVPN0"] = {"type": "OpenVPN", "security-level": "public", "description": "Old VPN", "connected": "no", "link": "down"}
        (root / "emu/rci-interface.json").write_text(json.dumps(ifs))
        curl = root / "opt/bin/curl"
        curl.write_text(read(curl).replace("s/Wireguard1/nwg1/", "s/Wireguard1/nwg1/;s/OpenVPN0/ovpn_br0/"))
        (root / "sys/class/net/ovpn_br0").mkdir()
        (root / "sys/class/net/ovpn_br0/tun_flags").write_text("0x1002\n")
        before = seed_native(root, LIVED_CONFIG)
        r = sh(root, "sh /emu/repo/install.sh --yes")
        out = r.stdout
        if r.returncode != 0 or "[ PASS ] VWARD установлен" not in out:
            fail(f"install on a lived router failed:\n{out}")
        for text in ("VPN: Wireguard1", "существующие списки, ссылки и маршруты оставлены без изменений"):
            if text not in out:
                fail(f"install output lacks {text!r}:\n{out}")
        native_preserved(root, before, "lived router")
        if read(root / "opt/etc/vward/device.conf").strip() != "VWARD_TUNNEL_INTERFACE=Wireguard1":
            fail(f"device.conf: {read(root / 'opt/etc/vward/device.conf')!r}")
        print("ok - lived router: own lists, subnet, DoH and protected AdaptiveAuto all preserved")
    finally:
        teardown(root)
    # Cron failure must leave every native setting exactly as it was.
    root = build(work, "clean8b", release)
    try:
        ifs = json.loads(read(root / "emu/rci-interface.json"))
        ifs["OpenVPN0"] = {"type": "OpenVPN", "security-level": "public", "description": "Old VPN", "connected": "no", "link": "down"}
        (root / "emu/rci-interface.json").write_text(json.dumps(ifs))
        curl = root / "opt/bin/curl"
        curl.write_text(read(curl).replace("s/Wireguard1/nwg1/", "s/Wireguard1/nwg1/;s/OpenVPN0/ovpn_br0/"))
        (root / "sys/class/net/ovpn_br0").mkdir()
        (root / "sys/class/net/ovpn_br0/tun_flags").write_text("0x1002\n")
        before = seed_native(root, LIVED_CONFIG)
        cdir = root / "opt/var/spool/cron/crontabs"
        shutil.rmtree(cdir, ignore_errors=True); cdir.parent.mkdir(parents=True, exist_ok=True); cdir.write_text("")
        r = sh(root, "sh /emu/repo/install.sh --yes")
        if r.returncode == 0:
            fail(f"the installation had to fail on cron:\n{r.stdout}")
        native_preserved(root, before, "lived router failed installation")
        print("ok - lived router, failed installation: native image never changed")
    finally:
        teardown(root)


OLD_TUNNEL_CONFIG = """system
    hostname Keenetic
!
interface Wireguard1
    description "My VPN"
!
interface OpkgTun4
    description "VLESS Germany"
!
object-group fqdn YouTube
    include youtube.com
!
object-group fqdn Discord
    include discord.com
!
object-group fqdn Telegram
    include telegram.org
!
object-group fqdn AdaptiveAuto
    include chatgpt.com
!
dns-proxy
    route object-group YouTube OpkgTun4 auto
    route object-group Discord OpkgTun4 auto
    route object-group Discord Wireguard1 auto
    route object-group Telegram Wireguard1 auto
    route object-group AdaptiveAuto OpkgTun4 auto
!
ip route 91.108.4.0 255.255.252.0 OpkgTun4 auto
ip name-server 8.8.8.8 youtube.com on OpkgTun4
"""


def old_tunnel_router(work, name, wireguard=True):
    root = build(work, name, OLD_TUNNEL_RELEASE[0])
    ifs = json.loads(read(root / "emu/rci-interface.json"))
    ifs["OpkgTun4"] = {"type": "OpkgTun", "security-level": "public", "description": "VLESS Germany", "connected": "no", "link": "down"}
    if not wireguard:
        ifs.pop("Wireguard1")
    (root / "emu/rci-interface.json").write_text(json.dumps(ifs))
    curl = root / "opt/bin/curl"
    curl.write_text(read(curl).replace("s/Wireguard1/nwg1/", "s/Wireguard1/nwg1/;s/OpkgTun4/opkgtun4/"))
    (root / "sys/class/net/opkgtun4").mkdir()
    (root / "sys/class/net/opkgtun4/tun_flags").write_text("0x1001\n")
    cfg = OLD_TUNNEL_CONFIG if wireguard else OLD_TUNNEL_CONFIG.replace("interface Wireguard1\n    description \"My VPN\"\n!\n", "").replace(
        "    route object-group Discord Wireguard1 auto\n", "").replace("    route object-group Telegram Wireguard1 auto\n", "")
    seed_native(root, cfg)
    return root


OLD_TUNNEL_RELEASE = [None]


def part9_old_tunnel(work, release):
    OLD_TUNNEL_RELEASE[0] = release
    root = old_tunnel_router(work, "clean9")
    try:
        before = read(root / "emu/running-config")
        r = sh(root, "sh /emu/repo/install.sh --yes")
        out = r.stdout
        if r.returncode != 0 or "[ PASS ] VWARD установлен" not in out or "VPN: Wireguard1" not in out or \
                "OpkgTun4: списков доменов 2, подсетей 1, DNS через туннель 1" not in out or \
                "Установщик не изменяет эти маршруты и DNS" not in out:
            fail(f"install with an old tunnel failed:\n{out}")
        native_preserved(root, before, "old tunnel")
        print("ok - old tunnel: all native routes including ordered duplicates and DNS preserved")
    finally:
        teardown(root)
    root = old_tunnel_router(work, "clean9b")
    try:
        before = read(root / "emu/running-config")
        cdir = root / "opt/var/spool/cron/crontabs"
        shutil.rmtree(cdir, ignore_errors=True); cdir.parent.mkdir(parents=True, exist_ok=True); cdir.write_text("")
        r = sh(root, "sh /emu/repo/install.sh --yes")
        if r.returncode == 0:
            fail(f"the installation had to fail on cron:\n{r.stdout}")
        native_preserved(root, before, "old tunnel failed installation")
        print("ok - old tunnel, failed installation: no native changes to undo")
    finally:
        teardown(root)
    root = old_tunnel_router(work, "clean9c", wireguard=False)
    try:
        before = read(root / "emu/running-config")
        r = sh(root, "sh /emu/repo/install.sh --yes")
        out = r.stdout
        if r.returncode != 0 or "[ PASS ] VWARD установлен" not in out or "туннель VWARD без настроек" not in out or "Установщик не изменяет эти маршруты и DNS" not in out:
            fail(f"only the old tunnel: install, preserve native configuration:\n{out}")
        native_preserved(root, before, "only old tunnel")
        print("ok - only the old tunnel: no native changes")
    finally:
        teardown(root)


def main():
    if os.geteuid() != 0:
        sys.exit("check-install-emulated: needs root (chroot, mknod, mount)")
    for tool in ("busybox", "jq", "openssl", "cc"):
        if not shutil.which(tool):
            sys.exit(f"check-install-emulated: {tool} is required")
    work = Path(tempfile.mkdtemp(prefix="vward-install."))
    try:
        release = sign_release(work)
        part1_install_uninstall(work, release)
        part2_bad_package(work, release)
        part3_two_vpns(work, release)
        part4_check(work, release)
        part5_old_firmware(work, release)
        part6_choice_agh_reinstall(work, release)
        part7_reformatted_drive(work, release)
        part8_lived_router(work, release)
        part9_old_tunnel(work, release)
    finally:
        shutil.rmtree(work, ignore_errors=True)
    print("INSTALL_EMULATED=PASS")


if __name__ == "__main__":
    main()
