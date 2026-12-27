#!/usr/bin/env python3
"""Several tunnels: the tunnel guard moves VWARD's routes to the best other tunnel that
answers when the one it routes through dies (nothing goes direct), brings them back when
the first answers three minutes in a row, and goes direct as before when no other tunnel
answers or the fallback is switched off; a tunnel failing again and again with no other one to go
to is told to the owner once. The quality script keeps the last hour of ping
samples and sums up the last 30 minutes."""

import json
import os
import re
import shutil
import subprocess
import tempfile
import time
from pathlib import Path
from curl_turn_fixture import curl_turn_fixture

ROOT = Path(__file__).resolve().parents[2]
GUARD = ROOT / "components/tunnel-guard/scripts/vward-tunnel-guard.sh"
QUALITY = ROOT / "components/tunnel-guard/scripts/vward-tunnel-quality.sh"


def fail(message: str) -> None:
    raise SystemExit(f"TUNNEL_FALLBACK=FAIL: {message}")


with tempfile.TemporaryDirectory() as tmp:
    tmp = Path(tmp)
    bin_ = tmp / "bin"; bin_.mkdir()
    etc = tmp / "etc"; etc.mkdir()
    gdir = tmp / "guard"; gdir.mkdir()
    health = tmp / "health"
    # The profile: routes through Wireguard0 (nwg0); the provider is eth3.
    (tmp / "iface").write_text("Wireguard0 nwg0")
    (tmp / "profile.sh").write_text(curl_turn_fixture() + f"""vward_profile_load() {{ read -r VWARD_TUNNEL_INTERFACE VWARD_TUNNEL_DEVICE < "{tmp}/iface"; VWARD_WAN_DEVICE=eth3; }}
VWARD_POLICY_GROUP=VwardGroup
vward_valid_ifname() {{ case "$1" in ''|*[!A-Za-z0-9_.:-]*) return 1;; esac; }}
vward_device_map() {{ printf 'I\\tWireguard0\\twireguard\\tnwg0\\nI\\tWireguard1\\twireguard\\tnwg1\\nI\\tWireguard2\\twireguard\\tnwg2\\n'; }}
vward_map_vpns() {{ printf '%s\\n' "$1" | awk -F '\\t' '$1=="I" {{print $2 " " $4}}'; }}
vward_note() {{ printf '%s|%s|%s\\n' "$1" "$2" "$4" >> "{tmp}/notes"; }}
""")
    # The components agent, asked to restart a tunnel's module, does it at once (here: the module
    # program itself, as the real agent does; every request is written down).
    admission = (ROOT / "components/runtime/lib/vward-runtime-admission.sh").read_text()
    engine = re.search(r"^vward_agent_engine\(\) \(\n.*?^\)\n", admission, re.S | re.M)
    if not engine:
        fail("missing real engine identity predicate")
    (tmp / "admission.sh").write_text(engine.group(0) + "vward_component_gate() { :; }\nvward_admission_enter() { :; }\nvward_admission_leave() { :; }\n"
                                      f'vward_agent_ask() {{ echo "$1" >> "{tmp}/asked"; t=${{1#*:}}; o=${{1%%:*}}; o=${{o#engine-}}; "$VWARD_VLESS_ENGINE_BIN" "$o" "$t" >/dev/null; }}\n')
    # The provider answers; every tunnel device fails curl (the guard's own check of the dead one).
    (bin_ / "curl").write_text('#!/bin/sh\nfor url do :; done\nhost=${url#http://}; host=${host%%/*}\nemit() { printf "h=%s\\nip=192.0.2.1\\nloc=DE\\ncolo=FRA\\nvisit_scheme=http\\n200" "$host"; }\ncase "$*" in *"--interface eth3"*) emit; exit 0 ;; esac\nprintf 000; exit 7\n')
    # Keenetic's dns-proxy routes of the lists, from the routes file.
    (tmp / "routes").write_text("")
    (bin_ / "ndmc").write_text(f'#!/bin/sh\necho "$*" >> "{tmp}/ndmc.log"\n'
                               f'[ "$2" = "show running-config" ] && {{ cat "{tmp}/ifaces"; echo dns-proxy; sed "s/^/    /" "{tmp}/routes"; echo "!"; }}\nexit 0\n')
    (tmp / "ifaces").write_text("".join(f"interface {n}\n!\n" for n in ("Wireguard0", "Wireguard1", "Wireguard2", "OpkgTun2")))
    # The quality summary the guard reads: name dev last_loss last_ms ok_streak samples loss avg jitter up fail_streak
    (bin_ / "quality").write_text(f'#!/bin/sh\ncat "{tmp}/summary"\n')
    # The Panel's helper: «tunnel NAME» moves the routes and changes the profile;
    # «domain-list GROUP TUNNEL» moves one list.
    (bin_ / "helper").write_text(f"""#!/bin/sh
echo "$* by_guard=${{VWARD_TUNNEL_BY_GUARD:-}}${{VWARD_SAVE_LATER:+ save_later=$VWARD_SAVE_LATER}}" >> "{tmp}/helper.log"
case "$1" in
    tunnel)
        case "$2" in Wireguard0) d=nwg0 ;; Wireguard1) d=nwg1 ;; Wireguard2) d=nwg2 ;; esac
        echo "$2 $d" > "{tmp}/iface" ;;
    domain-list) sed -i "s/^route object-group $2 .*/route object-group $2 $3 auto/" "{tmp}/routes" ;;
    *) exit 64 ;;
esac
echo result=changed
""")
    for f in bin_.iterdir():
        f.chmod(0o755)
    env = os.environ | {"VWARD_TLS_BROKEN_FLAG": str(tmp / "tls.broken"), "PATH": f"{bin_}:{os.environ['PATH']}", "VWARD_PROFILE_LIB": str(tmp / "profile.sh"),
                        "VWARD_ADMISSION_LIB": str(tmp / "admission.sh"), "VWARD_TUNNEL_HEALTH_STATE": str(health),
                        "VWARD_TUNNEL_GUARD_DIR": str(gdir), "VWARD_TUNNEL_GUARD_LOG": str(tmp / "guard.log"),
                        "VWARD_TUNNEL_GUARD_LOCK": str(tmp / "lock"), "VWARD_ETC": str(etc),
                        "VWARD_TUNNEL_QUALITY_BIN": str(bin_ / "quality"), "VWARD_CONSOLE_CONFIG_BIN": str(bin_ / "helper"),
                        "VWARD_CURL_BIN": str(bin_ / "curl"), "VWARD_NDMC": str(bin_ / "ndmc"),
                        "VWARD_VLESS_ETC": str(tmp / "no-vless"), "VWARD_VLESS_ENGINE_BIN": str(bin_ / "no-vless"),
                        "VWARD_AWG_ETC": str(tmp / "no-awg"), "VWARD_AWG_ENGINE_BIN": str(bin_ / "no-awg")}

    events = tmp / "sentinel-events"
    events.mkdir()
    env["VWARD_SENTINEL_EVENTS"] = str(events)

    def confirmed():
        # The silence already lasted 10 minutes and the watcher saw the link go down (owner 08.11:
        # nothing is done before that; the confirmation itself is checked at the end).
        st = gdir / "state"
        lines = [l for l in (st.read_text().splitlines() if st.exists() else []) if not l.startswith("DOWN_SINCE=")]
        st.write_text("\n".join(lines + [f"DOWN_SINCE={int(time.time()) - 600}"]) + "\n")
        for d in ("nwg0", "nwg1", "nwg2", "opkgtun2"):
            (events / f"{d}.down").write_text(f"{int(time.time()) - 300}\n")

    def run(status, summary, confirm=True):
        if status == "DOWN" and confirm:
            confirmed()
        health.write_text(f"STATUS={status}\nHTTP_EVIDENCE_VERSION=2\nLAST_CHECK={int(time.time())}\nCONFIG_STATE=up\n")
        (tmp / "summary").write_text(summary)
        r = subprocess.run(["sh", str(GUARD)], env=env, text=True, capture_output=True, timeout=60)
        if r.returncode != 0:
            fail(f"guard rc={r.returncode} {r.stderr[-300:]}")
        return r.stdout.split("\n", 1)[0]

    def fallback():
        f = gdir / "fallback"
        return f.read_text() if f.exists() else ""

    # Wireguard0 dies; Wireguard1 answers with loss, Wireguard2 cleanly: Wireguard2 is taken.
    alive = "Wireguard0\tnwg0\t100\t-\t0\t30\t40\t30\t5\t60\nWireguard1\tnwg1\t0\t90\t5\t30\t10\t90\t20\t100\nWireguard2\tnwg2\t0\t60\t30\t30\t0\t60\t4\t100\n"
    if run("DOWN", alive) != "ACTION=FALLBACK_SWITCH":
        fail(f"a dead tunnel with others alive must fall back: {(tmp / 'guard.log').read_text()}")
    if (tmp / "iface").read_text().split()[0] != "Wireguard2" or "tunnel Wireguard2 by_guard=1" not in (tmp / "helper.log").read_text():
        fail("the routes must go to the best answering tunnel through the helper")
    if not fallback().startswith("FROM=Wireguard0") or " down" in ((tmp / "ndmc.log").read_text() if (tmp / "ndmc.log").exists() else ""):
        fail(f"the first tunnel is remembered and nothing is switched off: {fallback()}")
    if "|to=Wireguard2|from=Wireguard0" not in (tmp / "guard.log").read_text():
        fail("the guard log names where the routes went")
    # Wireguard0 answers 14 minutes: not yet; 15: the routes come back.
    if run("UP", "Wireguard0\tnwg0\t0\t50\t14\t30\t60\t50\t5\t40\n") != "ACTION=KEEP_UP":
        fail("14 minutes are not enough to come back")
    if run("UP", "Wireguard0\tnwg0\t0\t50\t15\t30\t60\t50\t5\t40\n") != "ACTION=FALLBACK_RETURN":
        fail("15 minutes bring the routes back")
    if (tmp / "iface").read_text().split()[0] != "Wireguard0" or fallback():
        fail("back on the first tunnel, nothing to remember")
    # The guard had the tunnel down and it answers again, but Keenetic still has it switched
    # off: the guard turns it on before it forgets (it must never stay off for good).
    (gdir / "state").write_text("MODE=AUTO\nDOWN_STREAK=0\nFAILOPEN_ACTIVE=1\nLAST_RECOVERY_TEST=0\nLAST_ACTION=FAILOPEN_DOWN\n")
    (tmp / "ndmc.log").write_text("")
    health.write_text(f"STATUS=UP\nHTTP_EVIDENCE_VERSION=2\nLAST_CHECK={int(time.time())}\nCONFIG_STATE=down\n")
    (tmp / "summary").write_text("")
    r = subprocess.run(["sh", str(GUARD)], env=env, text=True, capture_output=True, timeout=60)
    if r.stdout.split("\n", 1)[0] != "ACTION=FAILOPEN_RESTORED" or "interface Wireguard0 up" not in (tmp / "ndmc.log").read_text():
        fail(f"restored but left off in Keenetic: {r.stdout[:80]!r} {(tmp / 'ndmc.log').read_text()!r}")
    if "FAILOPEN_ACTIVE=0" not in (gdir / "state").read_text():
        fail("restored: the guard no longer holds the tunnel")
    # With the guard disabled, the first run records the transition. Steady state
    # must leave the persistent state and log alone while keeping the CLI status.
    disabled = etc / "tunnel-guard.disabled"
    disabled.touch()
    if run("UP", "") != "ACTION=DISABLED_BY_USER":
        fail("the disabled guard must still report its status")
    state = gdir / "state"
    log = tmp / "guard.log"
    previous_log = log.read_text()
    previous_state = state.stat().st_ino
    if "|DISABLED_BY_USER|restored=0" not in previous_log:
        fail("the transition to disabled must be logged")
    if run("UP", "") != "ACTION=DISABLED_BY_USER" or log.read_text() != previous_log or state.stat().st_ino != previous_state:
        fail("a guard that stays disabled must not rewrite its state or add another event")
    disabled.unlink()
    # Return switched off: the routes stay where they are.
    (etc / "tunnel-return.disabled").write_text("x")
    run("DOWN", alive)
    if run("UP", "Wireguard0\tnwg0\t0\t50\t9\t30\t0\t50\t5\t100\n") != "ACTION=KEEP_UP" or (tmp / "iface").read_text().split()[0] != "Wireguard2":
        fail("with the return switched off the routes stay on the fallback")
    (etc / "tunnel-return.disabled").unlink()
    (tmp / "iface").write_text("Wireguard0 nwg0"); (gdir / "fallback").unlink(); (gdir / "state").unlink()
    # Nothing else answers, or the fallback is off: direct, as before (the tunnel is taken down).
    if run("DOWN", "Wireguard1\tnwg1\t100\t-\t0\t30\t100\t-\t-\t0\n") != "ACTION=FAILOPEN_DOWN":
        fail("with no tunnel alive the lists go direct")
    # When and why, for the Panel's notification; kept across runs, gone once the tunnel is back.
    gst = (gdir / "state").read_text()
    if "FAILOPEN_REASON=silent,no_fallback\n" not in gst or "FAILOPEN_AT=" not in gst or "|reason=silent,no_fallback" not in (tmp / "guard.log").read_text():
        fail(f"the guard must write when and why it switched the tunnel off: {gst!r}")
    at = [l for l in gst.splitlines() if l.startswith("FAILOPEN_AT=")][0]
    run("DOWN", "Wireguard1\tnwg1\t100\t-\t0\t30\t100\t-\t-\t0\n")
    if at not in (gdir / "state").read_text():
        fail("the time the tunnel went off must not move on the next runs")
    if run("UP", "") != "ACTION=FAILOPEN_RESTORED" or "FAILOPEN_AT" in (gdir / "state").read_text() or "FAILOPEN_REASON" in (gdir / "state").read_text():
        fail(f"back on: nothing left to tell {(gdir / 'state').read_text()!r}")
    (gdir / "state").unlink(); (tmp / "ndmc.log").unlink()
    (etc / "tunnel-fallback.disabled").write_text("x")
    if run("DOWN", alive) != "ACTION=FAILOPEN_DOWN" or "interface Wireguard0 down" not in (tmp / "ndmc.log").read_text():
        fail("with the fallback off the lists go direct")
    if "FAILOPEN_REASON=silent,fallback_off\n" not in (gdir / "state").read_text():
        fail("with the fallback off the reason says so")
    if "warn|«{t}» выключен агентом VPN|t-Wireguard0" not in (tmp / "notes").read_text():
        fail("the switch-off is not in the bell's history")

    # Keenetic's lists with their own tunnel: Games on Wireguard1 moves when Wireguard1 fails
    # two samples in a row; VWARD's group and AdaptiveAuto follow VWARD's tunnel, not this.
    (etc / "tunnel-fallback.disabled").unlink(); (gdir / "state").unlink()
    (tmp / "iface").write_text("Wireguard0 nwg0"); (tmp / "helper.log").write_text("")
    (tmp / "routes").write_text("route object-group Games Wireguard1 auto\nroute object-group Video Wireguard2 auto\n"
                                "route object-group AdaptiveAuto Wireguard1 auto\nroute object-group VwardGroup Wireguard1 auto\n"
                                "route object-group Local ISP auto\n")
    lists = gdir / "lists-fallback"

    def q(w0, w1, w2):
        # ok_streak, fail_streak per tunnel; Wireguard2 is faster than Wireguard0.
        row = lambda n, ms, s: f"Wireguard{n}\tnwg{n}\t{0 if s[0] else 100}\t{ms if s[0] else '-'}\t{s[0]}\t30\t0\t{ms}\t2\t100\t{s[1]}\n"
        return row(0, 60, w0) + row(1, 50, w1) + row(2, 40, w2)

    def route(g):
        return next(l.split()[3] for l in (tmp / "routes").read_text().splitlines() if l.split()[2] == g)

    # The quality check pinged one tunnel: nowhere to move a list, the guard spends nothing.
    qd = tmp / "qmap"; qd.mkdir()
    env["VWARD_TUNNEL_QUALITY_DIR"] = str(qd)
    (qd / "map").write_text(f"{qd}/p.1\tWireguard1\tnwg1\n")
    run("UP", q((30, 0), (0, 2), (30, 0)))
    if route("Games") != "Wireguard1" or lists.exists():
        fail("with one tunnel pinged no list is moved")
    (qd / "map").write_text("".join(f"{qd}/p.{n + 1}\tWireguard{n}\tnwg{n}\n" for n in range(3)))
    if run("UP", q((30, 0), (0, 1), (30, 0))) != "ACTION=KEEP_UP" or route("Games") != "Wireguard1" or lists.exists():
        fail("one failed sample is not enough to move a list")
    run("UP", q((30, 0), (0, 2), (30, 0)))
    if route("Games") != "Wireguard2" or route("Video") != "Wireguard2" or not lists.read_text().startswith("Games\tWireguard1\tWireguard2\t"):
        fail(f"the list goes to the best answering tunnel and is remembered: {(tmp / 'routes').read_text()}")
    helper_log = (tmp / "helper.log").read_text()
    if "domain-list Games Wireguard2 by_guard=1" not in helper_log or "AdaptiveAuto" in helper_log or "VwardGroup" in helper_log:
        fail(f"only the list is moved, through the helper: {helper_log}")
    if "|LIST_FALLBACK|list=Games|to=Wireguard2|from=Wireguard1" not in (tmp / "guard.log").read_text():
        fail("the guard log names the list moved")
    before = lists.stat().st_mtime_ns
    run("UP", q((30, 0), (0, 3), (30, 0)))
    if helper_log != (tmp / "helper.log").read_text() or lists.stat().st_mtime_ns != before:
        fail("a list already moved is not moved or written again")
    # Its new tunnel dies too: on to Wireguard0, the first tunnel is still Wireguard1.
    run("UP", q((30, 0), (0, 4), (0, 2)))
    if route("Games") != "Wireguard0" or route("Video") != "Wireguard0" or not lists.read_text().startswith("Games\tWireguard1\tWireguard0\t"):
        fail(f"a list moved on keeps its first tunnel: {lists.read_text() if lists.exists() else ''}")
    # Both answer 14 minutes: not yet (a tunnel answering a few minutes and failing again moved
    # 19 lists back and forth every quarter of an hour); 15: each list comes back to its own
    # first tunnel, the helper does not save each, the guard saves once for all of them.
    run("UP", q((30, 0), (14, 0), (14, 0)))
    if route("Games") != "Wireguard0" or route("Video") != "Wireguard0":
        fail("14 minutes are not enough to bring a list back")
    (tmp / "ndmc.log").write_text(""); (tmp / "helper.log").write_text("")
    run("UP", q((30, 0), (15, 0), (15, 0)))
    if route("Games") != "Wireguard1" or route("Video") != "Wireguard2" or lists.exists() or \
            "|LIST_RETURN|list=Games|to=Wireguard1|from=Wireguard0" not in (tmp / "guard.log").read_text():
        fail("15 minutes bring the lists back and nothing is remembered")
    if (tmp / "helper.log").read_text().count("save_later=1") != 2 or (tmp / "ndmc.log").read_text().count("system configuration save") != 1:
        fail(f"two lists back: one save for both: {(tmp / 'helper.log').read_text()!r} {(tmp / 'ndmc.log').read_text()!r}")
    # Keenetic was too busy to save on an earlier run: asked again on the next one, nothing moved.
    (tmp / "ndmc.log").write_text("")
    (gdir / "lists-save.pending").write_text("")
    run("UP", q((30, 0), (15, 0), (15, 0)))
    if (gdir / "lists-save.pending").exists() or "system configuration save" not in (tmp / "ndmc.log").read_text():
        fail("a save Keenetic refused is asked again on the next run")
    # Someone routes the moved list elsewhere: the guard forgets it and leaves it there.
    run("UP", q((30, 0), (0, 2), (30, 0)))
    (tmp / "routes").write_text((tmp / "routes").read_text().replace("Games Wireguard2", "Games ISP"))
    run("UP", q((30, 0), (5, 0), (30, 0)))
    if route("Games") != "ISP" or lists.exists():
        fail("a list routed elsewhere by hand is forgotten, not brought back")
    # Nothing answers, or the fallback is off: the list stays on its tunnel.
    (tmp / "routes").write_text("route object-group Games Wireguard1 auto\n")
    run("UP", q((30, 0), (0, 2), (0, 2)).replace("Wireguard0\tnwg0\t0\t60\t30", "Wireguard0\tnwg0\t100\t-\t0"))
    if route("Games") != "Wireguard1" or lists.exists():
        fail("with no tunnel answering the list stays")
    (etc / "tunnel-fallback.disabled").write_text("x")
    run("UP", q((30, 0), (0, 2), (30, 0)))
    if route("Games") != "Wireguard1" or lists.exists():
        fail("with the fallback off the list stays")
    (etc / "tunnel-fallback.disabled").unlink()

    # «Выбирать лучший туннель»: a tunnel 30% better for 15 minutes takes VWARD's routes, at
    # most once in 30 minutes; off by default.
    qstate = tmp / "qstate"
    env["VWARD_TUNNEL_AUTO_STATE"] = str(qstate)
    (tmp / "routes").write_text("")
    (tmp / "iface").write_text("Wireguard0 nwg0")

    def qq(ms0, ms2, sp0="-", sp2="-", n=20):
        return (f"Wireguard0\tnwg0\t0\t{ms0}\t{n}\t{n}\t0\t{ms0}\t5\t100\t0\t{sp0}\t-\n"
                f"Wireguard2\tnwg2\t0\t{ms2}\t{n}\t{n}\t0\t{ms2}\t5\t100\t0\t{sp2}\t-\n")

    def qget(k):
        return dict(l.split("=", 1) for l in qstate.read_text().splitlines()).get(k, "")

    if run("UP", qq(100, 50)) != "ACTION=KEEP_UP" or qstate.exists():
        fail("the choice by quality is off by default")
    (etc / "tunnel-auto.conf").write_text("ENABLED=1\n")
    run("UP", qq(100, 50, n=10))
    if qget("BETTER"):
        fail("15 samples are needed before a tunnel counts as better")
    run("UP", qq(100, 80))
    if qget("BETTER"):
        fail("20% better is not enough")
    run("UP", qq(100, 50))
    if qget("BETTER") != "Wireguard2" or (tmp / "iface").read_text().split()[0] != "Wireguard0":
        fail("a better tunnel is noted first, nothing switched")
    qstate.write_text(qstate.read_text().replace(f"SINCE={qget('SINCE')}", f"SINCE={int(time.time()) - 1000}"))
    if run("UP", qq(100, 50)) != "ACTION=QUALITY_SWITCH" or (tmp / "iface").read_text().split()[0] != "Wireguard2":
        fail(f"better for 15 minutes: the routes go there {qstate.read_text()}")
    if qget("FROM") != "Wireguard0" or qget("TO") != "Wireguard2" or "|QUALITY_SWITCH|" not in (tmp / "guard.log").read_text():
        fail("the switch is remembered for the Panel and logged")
    # Wireguard0 is better now, for long enough, but the last switch was just now.
    run("UP", qq(40, 100))
    qstate.write_text(qstate.read_text().replace(f"SINCE={qget('SINCE')}", f"SINCE={int(time.time()) - 1000}"))
    if run("UP", qq(40, 100)) != "ACTION=KEEP_UP" or (tmp / "iface").read_text().split()[0] != "Wireguard2":
        fail("at most one switch in 30 minutes")
    # By speed: only tunnels with a measured speed; by ping the jitter counts double.
    (tmp / "iface").write_text("Wireguard0 nwg0"); qstate.unlink()
    (etc / "tunnel-auto.conf").write_text("ENABLED=1\nCRITERION=speed\n")
    run("UP", qq(100, 50))
    if qget("BETTER"):
        fail("by speed nothing is chosen without a measured speed")
    run("UP", qq(40, 100, "20.0", "50.0"))
    if qget("BETTER") != "Wireguard2":
        fail("by speed the faster tunnel wins, whatever its ping")
    (etc / "tunnel-auto.conf").write_text("ENABLED=1\nCRITERION=ping\n")
    run("UP", qq(40, 100, "20.0", "50.0"))
    if qget("BETTER"):
        fail("by ping the faster download does not count")
    (etc / "tunnel-auto.conf").write_text("ENABLED=0\n")
    run("UP", qq(100, 50))
    if qstate.exists():
        fail("switched off: nothing is kept")

    # The quality script: the samples of all tunnels at once, summed for 30 minutes.
    qdir = tmp / "q"
    (bin_ / "ping").write_text('#!/bin/sh\ncase "$*" in *nwg1*) printf "3 packets transmitted, 0 packets received, 100%% packet loss\\n" ;; '
                                '*) printf "3 packets transmitted, 3 packets received, 0%% packet loss\\nround-trip min/avg/max = 40.1/41.6/43.0 ms\\n" ;; esac\n')
    (bin_ / "ping").chmod(0o755)
    sysfs = tmp / "sys"
    for d in ("nwg0", "nwg1"):
        (sysfs / d).mkdir(parents=True)
    # The speed file and lock in the test's folder from the start, and no speed by itself:
    # between 03:00 and 05:00 the night measurement would start in the background.
    qenv = env | {"VWARD_TUNNEL_QUALITY_DIR": str(qdir), "VWARD_PING": str(bin_ / "ping"), "VWARD_SYSFS_NET": str(sysfs),
                  "VWARD_TUNNEL_SPEED_FILE": str(tmp / "speed.tsv"), "VWARD_TUNNEL_SPEED_LOCK": str(tmp / "slock")}
    (etc / "tunnel-auto.conf").write_text("SPEED=off\n")
    old = int(time.time()) - 7200
    qdir.mkdir(); (qdir / "samples.tsv").write_text(f"{old}\tWireguard0\tnwg0\t0\t10\n")
    for _ in range(2):
        subprocess.run(["sh", str(QUALITY)], env=qenv, check=True, timeout=60)
    lines = (qdir / "samples.tsv").read_text().splitlines()
    if len(lines) != 4 or any(l.startswith(str(old)) for l in lines):
        fail(f"an hour of samples, both tunnels, a missing device skipped: {lines}")
    summ = subprocess.run(["sh", str(QUALITY), "summary"], env=qenv, text=True, capture_output=True, check=True).stdout.splitlines()
    if summ != ["Wireguard0\tnwg0\t0\t42\t2\t2\t0\t42\t0\t100\t0\t-\t-", "Wireguard1\tnwg1\t100\t-\t0\t2\t100\t-\t-\t0\t2\t-\t-"]:
        fail(f"summary: {summ}")
    # The speed: 10 MB through every tunnel one after another; less than 1 MB counts as 0.
    speed = tmp / "speed.tsv"
    (bin_ / "scurl").write_text(f'#!/bin/sh\necho "$*" >> "{tmp}/scurl.log"\ncase "$*" in *nwg0*) printf "10000000 2500000" ;; *) printf "500 100"; exit 28 ;; esac\n')
    (bin_ / "scurl").chmod(0o755)
    qenv |= {"VWARD_TUNNEL_SPEED_FILE": str(speed), "VWARD_CURL_BIN": str(bin_ / "scurl"), "VWARD_TUNNEL_SPEED_LOCK": str(tmp / "slock")}
    subprocess.run(["sh", str(QUALITY), "speed"], env=qenv, check=True, timeout=60)
    rows = [l.split("\t") for l in speed.read_text().splitlines()]
    if [(r[0], r[3]) for r in rows] != [("Wireguard0", "20.0"), ("Wireguard1", "0")] or (tmp / "slock").exists():
        fail(f"speed: {rows}")
    summ = subprocess.run(["sh", str(QUALITY), "summary"], env=qenv, text=True, capture_output=True, check=True).stdout.splitlines()
    if [l.split("\t")[11] for l in summ] != ["20.0", "0"] or summ[0].split("\t")[12] != rows[0][2]:
        fail(f"the summary carries the speed: {summ}")
    # One measurement at a time (two taps started two, Viva 2026-10-16): a lock held by another
    # run measures nothing; the Panel takes the lock before it starts one, and that run measures.
    (tmp / "slock").mkdir(); speed.unlink()
    subprocess.run(["sh", str(QUALITY), "speed"], env=qenv, check=True, timeout=60)
    if speed.exists() or not (tmp / "slock").exists():
        fail("a measurement while another runs")
    subprocess.run(["sh", str(QUALITY), "speed"], env=qenv | {"VWARD_SPEED_LOCK_TAKEN": "1"}, check=True, timeout=60)
    if not speed.exists() or (tmp / "slock").exists():
        fail("the Panel's measurement with the lock it took")
    # Measured by itself: every 6 hours here (the default is at night), in the background.
    (etc / "tunnel-auto.conf").write_text("SPEED=6h\n")
    speed.write_text(f"Wireguard0\tnwg0\t{int(time.time()) - 3600}\t20.0\n")
    subprocess.run(["sh", str(QUALITY)], env=qenv, check=True, timeout=60)
    time.sleep(1)
    if speed.read_text().count("\n") != 1:
        fail("measured an hour ago: not again")
    speed.write_text(f"Wireguard0\tnwg0\t{int(time.time()) - 30000}\t20.0\n")
    subprocess.run(["sh", str(QUALITY)], env=qenv, check=True, timeout=60)
    for _ in range(50):
        if speed.read_text().count("\n") == 2:
            break
        time.sleep(0.2)
    else:
        fail(f"measured 8 hours ago: again {speed.read_text()}")
    (etc / "tunnel-auto.conf").write_text("SPEED=off\n")
    speed.write_text(f"Wireguard0\tnwg0\t1\t20.0\n")
    subprocess.run(["sh", str(QUALITY)], env=qenv, check=True, timeout=60)
    time.sleep(1)
    if speed.read_text().count("\n") != 1:
        fail("switched off: never measured")

    # The Panel's tunnel-quality: the tunnels, where VWARD's routes went and the lists moved.
    (tmp / "summary").write_text("Wireguard0\tnwg0\t0\t42\t2\t2\t0\t42\t0\t100\t0\nWireguard1\tnwg1\t100\t-\t0\t2\t100\t-\t-\t0\t2\n")
    (gdir / "fallback").write_text("FROM=Wireguard1\nAT=1759000000\n")
    lists.write_text("Games\tWireguard1\tWireguard0\t1759000100\nbad;x\tWireguard1\tWireguard0\t1\nshort\tWireguard1\n")
    r = subprocess.run(["sh", str(ROOT / "web/cgi-bin/api.cgi")], text=True, capture_output=True, timeout=60,
                       env=env | {"REQUEST_METHOD": "GET", "QUERY_STRING": "action=tunnel-quality", "JQ": shutil.which("jq"),
                                  "VWARD_ROOT_PREFIX": str(tmp / "root"), "VWARD_TUNNEL_FALLBACK_STATE": str(gdir / "fallback"),
                                  "VWARD_TUNNEL_LISTS_FALLBACK_STATE": str(lists)})
    got = json.loads(r.stdout.split("\n\n", 1)[1])
    if got.get("fallback_from") != "Wireguard1" or got.get("lists_moved") != [{"name": "Games", "from": "Wireguard1", "to": "Wireguard0", "at": 1759000100}]:
        fail(f"tunnel-quality: {got}")
    if [t["fail_streak"] for t in got.get("tunnels", [])] != [0, 2]:
        fail(f"tunnel-quality fail_streak: {got}")
    qstate.write_text("BETTER=Wireguard2\nSINCE=1759000200\nLAST=1759000300\nFROM=Wireguard0\nTO=bad;x\n")
    (etc / "tunnel-auto.conf").write_text("ENABLED=1\nCRITERION=ping\n")
    r = subprocess.run(["sh", str(ROOT / "web/cgi-bin/api.cgi")], text=True, capture_output=True, timeout=60,
                       env=env | {"REQUEST_METHOD": "GET", "QUERY_STRING": "action=tunnel-quality", "JQ": shutil.which("jq"),
                                  "VWARD_ROOT_PREFIX": str(tmp / "root"), "VWARD_CONSOLE_ETC": str(etc),
                                  "VWARD_TUNNEL_FALLBACK_STATE": str(gdir / "fallback"), "VWARD_TUNNEL_LISTS_FALLBACK_STATE": str(lists)})
    got = json.loads(r.stdout.split("\n\n", 1)[1])
    if got.get("auto") != {"enabled": True, "criterion": "ping", "speed": "night", "speed_running": False, "better": "Wireguard2",
                           "better_since": 1759000200, "last_at": 1759000300, "last_from": "Wireguard0", "last_to": None}:
        fail(f"tunnel-quality auto: {got.get('auto')}")

    # A tunnel of VWARD's own engine (Xray): after the guard switches the interface on again
    # (the recovery test), the engine starts the program afresh before the check - Xray does
    # not carry anything on an adapter that was switched off (Viva 2026-10-04).
    for f in ("fallback", "lists-fallback"):
        (gdir / f).unlink(missing_ok=True)
    (tmp / "iface").write_text("OpkgTun2 opkgtun2")
    vetc = tmp / "vless-etc"; vetc.mkdir()
    (vetc / "tunnels.tsv").write_text("0\tOpkgTun2\t203.0.113.5:443\tde\n")
    (bin_ / "vless").write_text(f'#!/bin/sh\necho "$*" >> "{tmp}/vless.log"\necho result=changed\n')
    (bin_ / "vless").chmod(0o755)
    (bin_ / "curl").write_text('#!/bin/sh\nfor url do :; done\nhost=${url#http://}; host=${host%%/*}\nemit() { printf "h=%s\\nip=192.0.2.1\\nloc=DE\\ncolo=FRA\\nvisit_scheme=http\\n200" "$host"; }\ncase "$*" in *"--interface eth3"*|*"--interface opkgtun2"*) emit; exit 0 ;; esac\nprintf 000; exit 7\n')
    (gdir / "state").write_text("MODE=AUTO\nDOWN_STREAK=0\nFAILOPEN_ACTIVE=1\nLAST_RECOVERY_TEST=0\nLAST_ACTION=STAY_DOWN\n")
    (tmp / "ndmc.log").write_text("")
    env |= {"VWARD_VLESS_ETC": str(vetc), "VWARD_VLESS_ENGINE_BIN": str(bin_ / "vless"),
            "VWARD_AWG_ETC": str(tmp / "no-awg"), "VWARD_AWG_ENGINE_BIN": str(bin_ / "no-awg")}
    health.write_text(f"STATUS=DOWN\nHTTP_EVIDENCE_VERSION=2\nLAST_CHECK={int(time.time())}\nCONFIG_STATE=down\n")
    (tmp / "summary").write_text("")
    r = subprocess.run(["sh", str(GUARD)], env=env, text=True, capture_output=True, timeout=60)
    if r.stdout.split("\n", 1)[0] != "ACTION=FAILOPEN_RECOVERED":
        fail(f"recovery of an engine tunnel: {r.stdout[:200]} {(tmp / 'guard.log').read_text()[-300:]}")
    if "ok|«{t}» снова включён агентом VPN|t-" not in (tmp / "notes").read_text():
        fail("the switch-on is not in the bell's history")
    if "interface OpkgTun2 up" not in (tmp / "ndmc.log").read_text() or (tmp / "vless.log").read_text() != "kick OpkgTun2\n" or \
            "engine-kick:OpkgTun2" not in (tmp / "asked").read_text():
        fail("after switching the interface on, the guard must start the engine's program afresh (kick: another server when it stays silent)")

    # An engine tunnel that stops carrying: the guard starts its program afresh and checks
    # again before anything goes direct (Viva 2026-10-04: de-vless went direct at 10:50).
    (bin_ / "vless").write_text(f'#!/bin/sh\necho "$*" >> "{tmp}/vless.log"\n: > "{tmp}/kicked"\necho result=changed\n')
    (bin_ / "curl").write_text('#!/bin/sh\nfor url do :; done\nhost=${url#http://}; host=${host%%/*}\nemit() { printf "h=%s\\nip=192.0.2.1\\nloc=DE\\ncolo=FRA\\nvisit_scheme=http\\n200" "$host"; }\n' + f'case "$*" in *"--interface eth3"*) emit; exit 0 ;; *"--interface opkgtun2"*) [ -e "{tmp}/kicked" ] && {{ emit; exit 0; }} ;; esac\nprintf 000; exit 7\n')
    (gdir / "state").write_text("MODE=AUTO\nDOWN_STREAK=0\nFAILOPEN_ACTIVE=0\nLAST_RECOVERY_TEST=0\nLAST_ACTION=KEEP_UP\n")
    (tmp / "vless.log").write_text(""); (tmp / "ndmc.log").write_text("")
    env["VWARD_GUARD_KICK_WAIT"] = "0"
    confirmed()
    health.write_text(f"STATUS=DOWN\nHTTP_EVIDENCE_VERSION=2\nLAST_CHECK={int(time.time())}\nCONFIG_STATE=up\n")
    r = subprocess.run(["sh", str(GUARD)], env=env, text=True, capture_output=True, timeout=60)
    if r.stdout.split("\n", 1)[0] != "ACTION=ENGINE_RESTARTED":
        fail(f"an engine tunnel is restarted before going direct: {r.stdout[:120]} {(tmp / 'guard.log').read_text()[-200:]}")
    if "interface OpkgTun2 down" in (tmp / "ndmc.log").read_text() or (tmp / "vless.log").read_text() != "kick OpkgTun2\n":
        fail("a restarted engine tunnel is not switched off")
    # Still silent after the restart: then direct, as before.
    (tmp / "kicked").unlink()
    (bin_ / "vless").write_text(f'#!/bin/sh\necho "$*" >> "{tmp}/vless.log"\necho result=changed\n')
    (gdir / "state").write_text("MODE=AUTO\nDOWN_STREAK=0\nFAILOPEN_ACTIVE=0\nLAST_RECOVERY_TEST=0\nLAST_ACTION=KEEP_UP\n")
    confirmed()
    r = subprocess.run(["sh", str(GUARD)], env=env, text=True, capture_output=True, timeout=60)
    if r.stdout.split("\n", 1)[0] != "ACTION=FAILOPEN_DOWN":
        fail(f"a tunnel silent after its restart goes direct: {r.stdout[:120]}")
    if "FAILOPEN_REASON=silent,restart_servers,no_fallback\n" not in (gdir / "state").read_text():
        fail(f"a VLESS tunnel's reason names the restart and the other servers: {(gdir / 'state').read_text()!r}")

    # A deleted tunnel leaves nothing behind: a list moved off it and the guard's own move
    # off it are forgotten (Viva 2026-10-04: «Списки переведены… Wireguard0 → de-vless» stayed
    # after Wireguard0 was deleted).
    (tmp / "routes").write_text("route object-group Games Wireguard2 auto\n")
    (gdir / "lists-fallback").write_text("Games\tWireguard9\tWireguard2\t1\n")
    (gdir / "fallback").write_text("FROM=Wireguard8\nAT=1\n")
    (gdir / "state").write_text("MODE=AUTO\nDOWN_STREAK=0\nFAILOPEN_ACTIVE=0\nLAST_RECOVERY_TEST=0\nLAST_ACTION=KEEP_UP\n")
    (bin_ / "curl").write_text('#!/bin/sh\nfor url do :; done\nhost=${url#http://}; host=${host%%/*}\nemit() { printf "h=%s\\nip=192.0.2.1\\nloc=DE\\ncolo=FRA\\nvisit_scheme=http\\n200" "$host"; }\nemit\nexit 0\n')
    (tmp / "summary").write_text(q((30, 0), (30, 0), (30, 0)))
    health.write_text(f"STATUS=UP\nHTTP_EVIDENCE_VERSION=2\nLAST_CHECK={int(time.time())}\nCONFIG_STATE=up\n")
    subprocess.run(["sh", str(GUARD)], env=env, text=True, capture_output=True, timeout=60)
    log = (tmp / "guard.log").read_text()
    if (gdir / "lists-fallback").exists() or "LIST_FALLBACK_FORGOTTEN|list=Games|on=Wireguard2|gone=Wireguard9" not in log:
        fail(f"a list moved off a deleted tunnel must be forgotten: {log[-300:]}")
    if (gdir / "fallback").exists() or "FALLBACK_FORGOTTEN|gone=Wireguard8" not in log:
        fail("the guard's move off a deleted tunnel must be forgotten")

    # The only tunnel keeps failing, no other answers (the Viva 2026-10-17 evening): the 4th bad
    # minute within the hour tells the owner once; more bad minutes tell nothing new.
    env["VWARD_TUNNEL_BAD"] = str(tmp / "bad")
    (gdir / "state").write_text("MODE=AUTO\nDOWN_STREAK=0\nFAILOPEN_ACTIVE=0\nLAST_RECOVERY_TEST=0\nLAST_ACTION=KEEP_UP\n")
    (tmp / "notes").write_text("")
    for i in range(3):
        run("DEGRADED", "")
    if "переключиться некуда" in (tmp / "notes").read_text():
        fail("three bad minutes already tell the owner")
    run("DEGRADED", "")
    run("DEGRADED", "")
    if (tmp / "notes").read_text().count("переключиться некуда") != 1 or "NO_ALTERNATIVE_NOTED|bad_minutes=4" not in (tmp / "guard.log").read_text():
        fail(f"the only failing tunnel with nowhere to go is not told once: {(tmp / 'notes').read_text()}")
    # Another tunnel answers: the agent has somewhere to go, nothing to tell.
    (tmp / "bad").unlink(); (tmp / "notes").write_text("")
    for i in range(5):
        run("DEGRADED", "Wireguard1\tnwg1\t0\t50\t30\t30\t0\t50\t4\t100\n")
    if "переключиться некуда" in (tmp / "notes").read_text():
        fail("told although another tunnel answers")
_js = (ROOT / "web/assets/vward-console.js").read_text()
_helper = (ROOT / "components/console/scripts/vward-console-config.sh").read_text()
if "filter(m => tunExists(m.from))" not in _js or "tunExists(S.tq.fallback_from)" not in _js:
    fail("the Panel must not report moves off a tunnel that no longer exists")
if 'awk -F \'\\t\' -v t="$1" \'$2 != t\' "$td_gd/lists-fallback"' not in _helper:
    fail("deleting a tunnel forgets the guard's moves off it")
# Keenetic must carry the tunnel, not only its program answer: an OpkgTun of Xray answers
# through its adapter while Keenetic has it switched off (a Viva, 2026-10-12, every site direct).
import re
guard_src = GUARD.read_text()
probe_pair = re.search(r"^probe_pair\(\)\n\{\n.*?^\}\n", guard_src, re.S | re.M).group(0)
wg_ok = re.search(r"^wg_ok\(\)\n\{\n.*?^\}\n", guard_src, re.S | re.M).group(0)
for state, ok in (("up\nup\n", True), ("down\ndown\n", False), ("up\ndown\n", False), ("", True)):
    sh = ("probe_iface() { return 0; }\nVWARD_TUNNEL_INTERFACE=OpkgTun2\n"
          f"vward_interface_state() {{ printf '{state}'; }}\n" + probe_pair + wg_ok + "wg_ok")
    if (subprocess.run(["sh", "-c", sh]).returncode == 0) != ok:
        fail(f"wg_ok with Keenetic saying {state!r}: expected {'answers' if ok else 'dead'}")
health_src = (ROOT / "components/tunnel-guard/scripts/vward-tunnel-health.sh").read_text()
if 'if [ "$CONFIG_STATE" = down ] || [ "$LINK_STATE" = down ]; then\n    GOOD=0' not in health_src:
    fail("the tunnel check must not call a tunnel Keenetic has off or without link working")
# An Xray tunnel answers ping inside its own adapter: its quality is three page requests through
# it, written like ping (two answered in 120 and 180 ms: 33 % loss, 150 ms).
qsrc = QUALITY.read_text()
hp = re.search(r"^http_probe\(\) \{\n.*?^\}\n", qsrc, re.S | re.M).group(0)
with tempfile.TemporaryDirectory() as t2:
    fc = Path(t2) / "curl"
    fc.write_text(f'#!/bin/sh\nn=$(cat {t2}/n 2>/dev/null || echo 0); n=$((n + 1)); echo $n > {t2}/n\n'
                  'case $n in 1) printf 200:0.120 ;; 2) printf 000:0 ; exit 28 ;; 3) printf 200:0.180 ;; esac\n')
    fc.chmod(0o755)
    out = subprocess.run(["sh", "-c", curl_turn_fixture() + f'CURL={fc}\nDIR={t2}\nVWARD_TLS_BROKEN_FLAG={t2}/tls.broken\nHTTP_TARGET=http://1.1.1.1/\n' + hp + "http_probe opkgtun2"], text=True, capture_output=True).stdout
    if "3 packets transmitted, 2 received, 33% packet loss" not in out or "= 120.0/150.0/180.0/" not in out:
        fail(f"an Xray tunnel measured by pages, not ping: {out!r}")
if 'grep -qx "$name"' not in qsrc or "http_probe \"$dev\"" not in qsrc:
    fail("the quality check must measure the VLESS tunnels by pages")
    # Confirmation (owner 08.11): DOWN_CONFIRM minutes by the clock, plus the watcher's link event.
    for f in list(gdir.iterdir()):
        f.unlink()
    for f in events.iterdir():
        f.unlink()
    (tmp / "iface").write_text("Wireguard0 nwg0")
    (tmp / "ndmc.log").write_text("")
    for _ in range(5):  # a burst of runs (sentinel events) within the first minute is not confirmation
        if run("DOWN", alive, confirm=False) != "ACTION=WAIT_DOWN_CONFIRM":
            fail(f"a burst of runs must not confirm: {(tmp / 'guard.log').read_text()[-300:]}")
    st = (gdir / "state").read_text()
    if "DOWN_SINCE=" not in st:
        fail(f"the start of the silence must be kept: {st!r}")
    (gdir / "state").write_text(st.replace([l for l in st.splitlines() if l.startswith("DOWN_SINCE=")][0], f"DOWN_SINCE={int(time.time()) - 600}"))
    if run("DOWN", alive, confirm=False) != "ACTION=WAIT_SENTINEL_CONFIRM":
        fail("silent 10 minutes without a link event: no action")
    (events / "nwg0.down").write_text(f"{int(time.time()) - 7200}\n")
    if run("DOWN", alive, confirm=False) != "ACTION=WAIT_SENTINEL_CONFIRM":
        fail("a link event from before the silence does not confirm it")
    if (tmp / "ndmc.log").read_text():
        fail("nothing may be sent before confirmation")
    run("UP", "")
    if "DOWN_SINCE" in (gdir / "state").read_text():
        fail("an answer ends the silence")
print("TUNNEL_FALLBACK=PASS")
