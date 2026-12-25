#!/usr/bin/env python3
"""List domains are bound to AdGuard Home in Keenetic (route engine, agh_bind).

Keenetic routes a list by the addresses it resolved itself; it asked the provider's DNS while
the devices asked AdGuard Home, and Google answers each with other addresses (Viva 2026-10-13:
9 of 148 addresses of YouTube in the route; with «ip name-server <AdGuard Home> s.youtube.com»
8 of 8). On a name of a list:
  * its list domain (the longest it falls under, «*.» taken off) is bound once, to AdGuard
    Home's address from its yaml (bind host, else the router), and Keenetic's configuration is
    left to be saved within the hour;
  * another name under that domain asks Keenetic nothing;
  * nothing while AdGuard Home is out of Keenetic's DNS chain or AdGuard Home already sends the
    list domains to Keenetic (route-dns: a binding back would make a circle);
  * a domain bound by hand (Smart DNS) is left alone; a refused one waits for its retry interval before it is asked again;
  * at most AGH_BIND_MAX domains (logged once);
  * only while Keenetic has room for DNS servers: 64 in all with the provider's, 8 kept free
    (Viva 2026-10-17: 64 of 64, the owner's Smart DNS refused);
  * at a start only the bindings Keenetic still has count, a refused one is tried again, and
    over Keenetic's limit VWARD's newest bindings are taken out (the owner's stay).
"""
import os
import shutil
import signal
import subprocess
import sys
import tempfile
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
ENGINE = (ROOT / "components/route-engine/scripts/vward-route-engine.sh").read_text()


def fail(msg):
    print(f"AGH_BIND=FAIL: {msg}")
    sys.exit(1)


fns = ENGINE[ENGINE.index("valid_fqdn()\n"):ENGINE.index("restore_adaptive_from_persist()\n")] + \
    ENGINE[ENGINE.index("AGH_BIND=\"${VWARD_AGH_BINDINGS"):ENGINE.index("handle_host()\n")]
shells = [["sh"]] + ([[str(Path(busybox).absolute()), "sh"]] if (busybox := shutil.which("busybox")) else [])

for shell in shells:
    with tempfile.TemporaryDirectory() as tmp:
        t = Path(tmp)
        (t / "bin").mkdir()
        (t / "bin/ndmc").write_text('#!/bin/sh\ncase "$2" in "show ip name-server") cat "$T/ns" 2>/dev/null; exit 0 ;; esac\n'
                                    'echo "$2" >> "$T/ndmc.log"\n'
                                    '[ ! -e "$T/refuse" ] || { echo "Command::Base error: refused"; exit 1; }\n')
        # Keenetic's own and the provider's servers: 2 here.
        (t / "ns").write_text("server:\n    address: 198.51.100.1\n    service: Dns::InterfaceSpecific-GigabitEthernet1\n"
                             "server:\n    address: 198.51.100.2\n    service: Dhcp::Client-GigabitEthernet1\n"
                             "server:\n    address: 192.0.2.1\n    service: Dns::Manager\n")
        (t / "bin/ndmc").chmod(0o755)
        (t / "manual").write_text("youtube.com\ngooglevideo.com\n*.video.example.net\nsmart.example\nextra.example\nzone\n")
        (t / "adaptive").write_text("blocked.example\n")
        yaml = t / "AdGuardHome.yaml"
        yaml.write_text("http:\n  address: 0.0.0.0:3000\ndns:\n  bind_hosts:\n    - 192.0.2.1\n  port: 65053\n")
        rc = t / "rc"
        rc.write_text("ip name-server 192.0.2.1:65053\nip name-server 192.0.2.1:65053 smart.example\n")
        script = t / "run.sh"
        script.write_text(f"""STATE_DIR="{t}"; MANUAL="{t}/manual"; ADAPTIVE="{t}/adaptive"; EVENT_LOG="{t}/events"
VWARD_DNS_SERVER=192.0.2.1
LISTS_CONF="{t}/domain-lists.conf"
re_acts() {{ [ "$(awk -F= -v k="$1" '$1 == k {{print $2; exit}}' "$LISTS_CONF" 2>/dev/null)" = 1 ]; }}
vward_running_config() {{ cat "{rc}"; }}
{fns}
case "$1" in
    ns) agh_ns ;;
    bind) agh_bind "$2" ;;
    prune) agh_bind_prune ;;
esac
""")
        env = {"PATH": f"{t}/bin:/usr/bin:/bin", "T": str(t), "VWARD_ADGUARD_CONFIG": str(yaml),
               "VWARD_DNS_CHAIN_STATE": str(t / "chain"), "VWARD_AGH_BIND_MAX": "4", "QNOW": "1000",
               "VWARD_ROUTE_DNS_ENABLED": str(t / "route-dns.enabled"), "VWARD_AGH_BINDINGS": str(t / "agh-bindings.txt")}
        bindings, ndlog, dirty, events = t / "agh-bindings.txt", t / "ndmc.log", t / "keenetic-config.dirty", t / "events"

        def run(*args):
            r = subprocess.run([*shell, str(script), *args], env=env, capture_output=True, text=True, timeout=30)
            if r.returncode:
                fail(f"{shell[0]} {args}: rc={r.returncode} {r.stderr}")
            return r.stdout.strip()

        def asked():
            return ndlog.read_text().splitlines() if ndlog.exists() else []

        def lines():
            return bindings.read_text().splitlines() if bindings.exists() else []

        if run("ns") != "192.0.2.1:65053":
            fail(f"{shell[0]} AdGuard Home's address from its yaml: {run('ns')!r}")
        yaml.write_text("dns:\n  bind_hosts:\n    - 0.0.0.0\n  port: 65053\n")
        if run("ns") != "192.0.2.1:65053":
            fail(f"{shell[0]} bound to all addresses: the router's: {run('ns')!r}")
        yaml.write_text("dns:\n  bind_hosts:\n    - 192.0.2.1\n  port: 53\n")
        if run("ns") != "":
            fail(f"{shell[0]} AdGuard Home on port 53 is Keenetic's place: no binding")
        yaml.write_text("dns:\n  bind_hosts:\n    - 192.0.2.1\n  port: 65053\n")

        # Out of the chain: nothing; without its yaml: nothing.
        (t / "chain").mkdir()
        (t / "chain/state").write_text("out\n")
        run("bind", "rr1---sn-a.googlevideo.com")
        if asked() or lines():
            fail(f"{shell[0]} AdGuard Home out of the chain: a list domain bound to it: {asked()}")
        (t / "chain/state").write_text("in\n")
        # «Домены маршрутов через DNS Keenetic» on: AdGuard Home sends them to Keenetic already.
        (t / "route-dns.enabled").write_text("")
        run("bind", "rr1---sn-a.googlevideo.com")
        if asked() or lines():
            fail(f"{shell[0]} route-dns on: a binding back would make a circle: {asked()}")
        (t / "route-dns.enabled").unlink()
        # Retirement migration preserves old requested intent in a separate
        # file. The old effective guard is gone only after proven cleanup;
        # requested=1 must not block existing observation or explicit act.
        (t / "route-dns.requested").write_text("1\n")

        # Owner 08.11: observation by default - without dns_bind_act=1 Keenetic is asked nothing.
        run("bind", "rr1---sn-a.googlevideo.com")
        if asked() or lines():
            fail(f"{shell[0]} observation by default: a list domain bound without dns_bind_act=1: {asked()}")
        (t / "domain-lists.conf").write_text("dns_bind_act=1\n")
        run("bind", "rr1---sn-a.googlevideo.com")
        if asked() != ["ip name-server 192.0.2.1:65053 googlevideo.com"] or lines() != ["googlevideo.com 192.0.2.1:65053"]:
            fail(f"{shell[0]} the list domain of a video server bound once: {asked()} {lines()}")
        if not dirty.exists() or "|AGH_BIND|googlevideo.com|" not in events.read_text():
            fail(f"{shell[0]} the binding is left to the hourly save and logged")
        run("bind", "rr7---sn-b.googlevideo.com")
        run("bind", "googlevideo.com")
        if len(asked()) != 1:
            fail(f"{shell[0]} another name of a bound domain asks Keenetic: {asked()}")
        run("bind", "a.b.video.example.net")
        if asked()[-1] != "ip name-server 192.0.2.1:65053 video.example.net":
            fail(f"{shell[0]} «*.» list entries: the domain under it: {asked()}")
        run("bind", "unlisted.example.org")
        run("bind", "a.zone")
        if len(asked()) != 2:
            fail(f"{shell[0]} a name of no list or a whole zone bound: {asked()}")
        # Bound by hand (Smart DNS): left alone, not looked at again.
        run("bind", "api.smart.example")
        if len(asked()) != 2 or "smart.example ext" not in lines():
            fail(f"{shell[0]} a domain bound by hand is changed: {asked()} {lines()}")
        # A refusal is timestamped and held strictly until the retry boundary.
        (t / "refuse").write_text("")
        run("bind", "www.youtube.com")
        run("bind", "m.youtube.com")
        yt = "ip name-server 192.0.2.1:65053 youtube.com"
        if asked().count(yt) != 1 or "youtube.com failed 1000" not in lines():
            fail(f"{shell[0]} refused binding must be held with its timestamp: {asked()} {lines()}")
        env["QNOW"] = "1059"
        run("bind", "m.youtube.com")
        if asked().count(yt) != 1:
            fail(f"{shell[0]} retry before 60 seconds: {asked()}")
        env["QNOW"] = "1060"
        run("bind", "m.youtube.com")
        if asked().count(yt) != 2 or lines().count("youtube.com failed 1060") != 1:
            fail(f"{shell[0]} retry at 60 seconds did not refresh one failure row: {asked()} {lines()}")
        (t / "refuse").unlink()
        # Three ready bindings plus one failed: a fourth ready binding still fits.
        run("bind", "x.blocked.example")
        run("bind", "y.blocked.example")
        if asked().count("ip name-server 192.0.2.1:65053 blocked.example") != 1:
            fail(f"{shell[0]} a failed binding consumed a ready slot: {asked()}")
        # Four ready bindings: a fifth waits and is logged only once.
        run("bind", "x.extra.example")
        run("bind", "y.extra.example")
        if any("extra.example" in a for a in asked()) or events.read_text().count("AGH_BIND_FULL") != 1:
            fail(f"{shell[0]} the ready limit: {asked()} {events.read_text()}")

        # A start: Keenetic has googlevideo.com (saved) and smart.example; video.example.net was
        # not saved before a reboot, youtube.com was refused - both go, to be made again on use.
        rc.write_text("ip name-server 192.0.2.1:65053\nip name-server 192.0.2.1:65053 smart.example\n"
                      "ip name-server 192.0.2.1:65053 googlevideo.com\n")
        run("prune")
        if lines() != ["googlevideo.com 192.0.2.1:65053", "smart.example ext"]:
            fail(f"{shell[0]} after a start only what Keenetic has: {lines()}")
        run("bind", "www.youtube.com")
        if asked().count("ip name-server 192.0.2.1:65053 youtube.com") != 3:
            fail(f"{shell[0]} a refused domain is tried again after a start: {asked()}")

        # Keenetic nearly full: 64 - 2 others - 8 free = 54 configured at most.
        env["VWARD_AGH_BIND_MAX"] = "200"
        rc.write_text("ip name-server 192.0.2.1:65053\n" + "".join(f"ip name-server 192.0.2.1:65053 own{i}.example\n" for i in range(53)))
        (t / "agh-bind-run").mkdir(exist_ok=True)
        env["VWARD_AGH_BIND_RUN"] = str(t / "agh-bind-run")
        n = len(asked())
        run("bind", "x.blocked.example")
        if len(asked()) != n or "keenetic=no_room" not in events.read_text():
            fail(f"{shell[0]} bound with no room in Keenetic: {asked()[n:]} {events.read_text()[-200:]}")
        # Over the limit at a start: VWARD's newest bindings go, the owner's stay.
        bindings.write_text("googlevideo.com 192.0.2.1:65053\nsmart.example ext\nnew1.example 192.0.2.1:65053\nnew2.example 192.0.2.1:65053\n")
        rc.write_text("ip name-server 192.0.2.1:65053\nip name-server 192.0.2.1:65053 smart.example\n"
                      "ip name-server 192.0.2.1:65053 googlevideo.com\nip name-server 192.0.2.1:65053 new1.example\n"
                      "ip name-server 192.0.2.1:65053 new2.example\n" + "".join(f"ip name-server 192.0.2.1:65053 own{i}.example\n" for i in range(51)))
        n = len(asked())
        run("prune")
        if asked()[n:] != ["no ip name-server 192.0.2.1:65053 new1.example", "no ip name-server 192.0.2.1:65053 new2.example"]:
            fail(f"{shell[0]} over Keenetic's limit: the newest VWARD bindings go: {asked()[n:]}")
        if lines() != ["googlevideo.com 192.0.2.1:65053", "smart.example ext"] or "AGH_UNBIND|new2.example" not in events.read_text():
            fail(f"{shell[0]} after the trim: {lines()}")


# A busy shared configuration/native command must not discard the next distinct
# list-domain query. Force the real asynchronous engine workers to contend at
# the mkdir lock, independently of machine speed. Fake only the router CLI.
for shell in shells:
    with tempfile.TemporaryDirectory() as tmp:
        t = Path(tmp)
        names = ["youtube.com", "googlevideo.com", "instagram.com"] + [
            f"extra{i}.example" for i in range(11)
        ]
        (t / "manual").write_text("\n".join(names) + "\n")
        (t / "adaptive").touch()
        (t / "AdGuardHome.yaml").write_text(
            "dns:\n  bind_hosts:\n    - 192.0.2.1\n  port: 65053\n"
        )
        script = t / "worker.sh"
        script.write_text(r"""STATE_DIR="$T"; MANUAL="$T/manual"; ADAPTIVE="$T/adaptive"; EVENT_LOG="$T/events"
VWARD_DNS_SERVER=192.0.2.1
HOST_REQUEST=$1
re_acts() { [ "$MODE" = act ]; }
vward_running_config() { printf '%s\n' 'object-group fqdn vpn-sites'; }
mkdir() {
    if [ "$1" = "$AGH_BIND_RUN/lock" ] && [ -d "$1" ]; then
        printf '' > "$T/contended.$HOST_REQUEST"
        [ ! -e "$T/slot.$HOST_REQUEST" ] || printf '' > "$T/waiting.$HOST_REQUEST"
    fi
    command mkdir "$@"
    rc=$?
    case "$1" in
        "$AGH_BIND_RUN"/wait.[1-4])
            if [ "$rc" = 0 ]; then
                read -r worker_pid _ < /proc/self/stat
                printf '%s %s\n' "$1" "$worker_pid" > "$T/slot.$HOST_REQUEST"
            fi ;;
    esac
    return "$rc"
}
ndmc() {
    case "$2" in
        'show ip name-server') return 0 ;;
        'ip name-server 192.0.2.1:65053 youtube.com')
            printf '' > "$T/first-held"
            while [ ! -e "$T/release" ]; do sleep 0.05; done ;;
    esac
    if ! command mkdir "$T/native-writer"; then
        printf '%s\n' "$2" >> "$T/concurrent-writer"
        return 1
    fi
    sleep 0.05
    printf '%s\n' "$2" >> "$T/writes"
    command rmdir "$T/native-writer"
}
nslookup() { printf '%s\n' "$1" >> "$T/lookups"; }
""" + fns + '''
[ "$HOST_REQUEST" != __prune__ ] || { agh_bind_prune; exit 0; }
agh_bind_start "$HOST_REQUEST"
agh_bind_stop
''')
        env = {
            "PATH": "/usr/bin:/bin", "T": str(t), "MODE": "act", "QNOW": "1000",
            "VWARD_AGH_BIND_RUN": str(t / "run"),
            "VWARD_AGH_BINDINGS": str(t / "bindings"),
            "VWARD_ADGUARD_CONFIG": str(t / "AdGuardHome.yaml"),
            "VWARD_DNS_CHAIN_STATE": str(t / "chain"),
            "VWARD_ROUTE_DNS_ENABLED": str(t / "route-dns.enabled"),
        }
        def wait_file(path):
            deadline = time.monotonic() + 5
            while not path.exists() and time.monotonic() < deadline:
                time.sleep(0.01)
            assert path.exists(), f"fixture failed to reach {path.name}"
        def spawn(name):
            return subprocess.Popen([*shell, str(script), name], env=env)
        def lines_at(name):
            p = t / name
            return p.read_text().splitlines() if p.exists() else []
        procs = []
        try:
            procs.append(spawn(names[0]))
            wait_file(t / "first-held")
            for name in names[1:3]:
                procs.append(spawn(name))
                wait_file(t / f"contended.{name}")
            (t / "release").touch()
            for proc in procs:
                assert proc.wait(timeout=10) == 0
            expected = sorted(f"ip name-server 192.0.2.1:65053 {n}" for n in names[:3])
            if sorted(lines_at("writes")) != expected or sorted(lines_at("lookups")) != sorted(names[:3]):
                fail(f"{shell[0]} distinct contended list names lost: writes={lines_at('writes')} lookups={lines_at('lookups')}")
            if sorted(lines_at("bindings")) != sorted(f"{n} 192.0.2.1:65053" for n in names[:3]):
                fail(f"{shell[0]} contended bindings ledger differs: {lines_at('bindings')}")
            # Repeats cause no additional writes.
            assert spawn(names[1]).wait(timeout=10) == 0
            assert sorted(lines_at("writes")) == expected

            # A bounded saturation episode (a pre-existing held lock and seven
            # independent names). Every request still gets native resolution
            # after refusal/timeout and a visible deferral, with no writes.
            (t / "run/lock").mkdir()
            started = time.monotonic()
            procs = [spawn(n) for n in names[3:10]]
            for proc in procs:
                assert proc.wait(timeout=12) == 0
            assert time.monotonic() - started < 12, "legacy binding wait not bounded"
            assert sorted(lines_at("writes")) == expected, "write without lock"
            assert all(lines_at("lookups").count(n) == 1 for n in names[3:10]), "native lookups lost during lock contention"
            for name in names[3:10]:
                assert any(f"|AGH_BIND_BUSY|{name}|" in line for line in lines_at("events")), f"silent deferral of {name}"
            busy = [line for line in lines_at("events") if "|AGH_BIND_BUSY|" in line]
            assert sum(line.endswith("|wait_timeout") for line in busy) == 4, "waiter limit not four"
            assert sum(line.endswith("|wait_unavailable") for line in busy) == 3, "saturated waiters not explicitly refused"
            assert list((t / "run").glob("wait.*")) == [], "waiter slot leaked"
            (t / "run/lock").rmdir()

            # Kill a real waiting worker while the other three are still live:
            # the next distinct request must reclaim its slot, never the live
            # owners. The actual native lock deliberately remains held.
            for path in t.glob("slot.*"):
                path.unlink()
            for path in t.glob("waiting.*"):
                path.unlink()
            (t / "run/lock").mkdir()
            live_names = names[3:7]
            procs = []
            for name in live_names:
                procs.append(spawn(name))
                wait_file(t / f"waiting.{name}")
            def slot_receipt(name):
                slot, pid = (t / f"slot.{name}").read_text().split()
                return Path(slot), int(pid)
            def marker_ok(pair):
                slot, pid = pair
                start = Path(f"/proc/{pid}/stat").read_text().rsplit(")", 1)[1].split()[19]
                return (slot / f"owner.{pid}.{start}").is_dir()
            old_slot, dead_pid = slot_receipt(live_names[0])
            survivors = {name: slot_receipt(name) for name in live_names[1:]}
            os.kill(dead_pid, signal.SIGKILL)
            assert procs[0].wait(timeout=2) == 0
            replacement = names[7]
            procs.append(spawn(replacement))
            try:
                wait_file(t / f"waiting.{replacement}")
            except AssertionError:
                fail(f"{shell[0]} killed waiter slot unreclaimed: {old_slot.exists()} replacement_events={[line for line in lines_at('events') if replacement in line]}")
            assert slot_receipt(replacement)[0] == old_slot, "dead waiter slot not reclaimed"
            assert all(slot_receipt(n) == pair and pair[0].is_dir() for n, pair in survivors.items()), "live waiter replaced"
            assert marker_ok(slot_receipt(replacement)) and all(marker_ok(pair) for pair in survivors.values()), "not actual worker PID/starttime"
            assert sorted(lines_at("writes")) == expected, "native write without original lock"
            (t / "run/lock").rmdir()
            for proc in procs[1:]:
                assert proc.wait(timeout=10) == 0
            expected += [f"ip name-server 192.0.2.1:65053 {n}" for n in live_names[1:] + [replacement]]
            expected.sort()
            assert sorted(lines_at("writes")) == expected, "surviving/replacement native writes lost"
            assert not (t / "concurrent-writer").exists(), "parallel native writers after waiter reclamation"
            assert not list((t / "run").glob("wait.*")), "waiter slot leaked after reclamation"
            print(f"AGH_BIND_DEAD_WAITER {shell[0]} PASS: SIGKILL reclaimed, three live waiters retained, exclusive native writes")

            # Test PID reuse without depending on kernel PID recycling: a
            # syntactically valid marker names our live PID but wrong start
            # tick. Also test a real live marker and an unknown foreign entry.
            me = os.getpid()
            start = Path("/proc/self/stat").read_text().rsplit(")", 1)[1].split()[19]
            for mode, name in (("reused-pid", names[10]), ("empty-aged", names[11])):
                lock = t / "run/lock"
                lock.mkdir()
                stale = t / "run/wait.1"
                stale.mkdir()
                live = t / "run/wait.2"
                live.mkdir()
                live_mark = live / f"owner.{me}.{start}"
                live_mark.mkdir()
                foreign = t / "run/wait.3"
                foreign.mkdir()
                (foreign / "foreign").mkdir()
                (foreign / "owner.999999").mkdir()
                if mode == "reused-pid":
                    (stale / f"owner.{me}.{int(start) + 1}").mkdir()
                old = time.time() - 300
                for path in (stale, live, foreign):
                    os.utime(path, (old, old))
                # Startup prune must not touch the live waiter, unknown marker,
                # or currently held native lock. The old empty/stale slot can go.
                assert spawn("__prune__").wait(timeout=3) == 0
                assert lock.is_dir() and live_mark.is_dir() and (foreign / "foreign").is_dir() and (foreign / "owner.999999").is_dir()
                assert not stale.exists(), f"{mode}: stale waiter survived prune"
                # Test lazy reaping on ordinary contention, not just prune.
                stale.mkdir()
                if mode == "reused-pid":
                    (stale / f"owner.{me}.{int(start) + 1}").mkdir()
                os.utime(stale, (old, old))
                proc = spawn(name)
                procs.append(proc)
                wait_file(t / f"waiting.{name}")
                assert slot_receipt(name)[0] == stale
                assert live_mark.is_dir() and (foreign / "foreign").is_dir() and (foreign / "owner.999999").is_dir()
                assert sorted(lines_at("writes")) == expected
                lock.rmdir()
                assert proc.wait(timeout=10) == 0
                expected.append(f"ip name-server 192.0.2.1:65053 {name}")
                expected.sort()
                assert sorted(lines_at("writes")) == expected
                assert not (t / "concurrent-writer").exists()
                assert live_mark.is_dir() and (foreign / "foreign").is_dir() and (foreign / "owner.999999").is_dir()
                live_mark.rmdir()
                live.rmdir()
                (foreign / "foreign").rmdir()
                (foreign / "owner.999999").rmdir()
                foreign.rmdir()
            print(f"AGH_BIND_STALE_WAITER {shell[0]} PASS: reused PID/starttime, aged empty, live/foreign markers and native lock preserved")

            # An ordinary no-opt-in configuration does not acquire a native
            # writer even if the historical AGH yaml still exists.
            env["MODE"] = "watch"
            (t / "run/lock").mkdir()
            # Observation is never queued behind the legacy writer.
            assert spawn(names[3]).wait(timeout=2) == 0
            assert not list((t / "run").glob("wait.*"))
            (t / "run/lock").rmdir()
            assert spawn(names[3]).wait(timeout=10) == 0
            assert sorted(lines_at("writes")) == expected
            assert any(f"|AGH_BIND_WOULD|{names[3]}|" in line for line in lines_at("events"))

            # A change made while waiting may invalidate the request. The
            # route-DNS loop guard must be rechecked under the acquired lock.
            env["MODE"] = "act"
            for change in ("route-dns", "removed-list"):
                (t / "run/lock").mkdir()
                for prefix in ("contended", "slot", "waiting"):
                    (t / f"{prefix}.{names[8]}").unlink(missing_ok=True)
                proc = spawn(names[8])
                procs.append(proc)
                wait_file(t / f"waiting.{names[8]}")
                if change == "route-dns":
                    (t / "route-dns.enabled").touch()
                else:
                    (t / "manual").write_text("\n".join(n for n in names if n != names[8]) + "\n")
                (t / "run/lock").rmdir()
                assert proc.wait(timeout=10) == 0
                assert sorted(lines_at("writes")) == expected, f"stale request after {change}"
                (t / "route-dns.enabled").unlink(missing_ok=True)

            # VWARD DNS without an AGH runtime/config has no legacy upstream
            # address, even when a historical act setting is still present.
            (t / "AdGuardHome.yaml").unlink()
            assert spawn(names[9]).wait(timeout=10) == 0
            assert sorted(lines_at("writes")) == expected
            print(f"AGH_BIND_CONTENTION {shell[0]} PASS: 3 distinct + repeat, 4 timeout + 3 saturated, native lookups retained, watch/stale/no-AGH no writes")
        finally:
            (t / "release").touch()
            for proc in procs:
                if proc.poll() is None:
                    proc.kill()
                    proc.wait()

print("AGH_BIND=PASS")
