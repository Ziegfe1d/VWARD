#!/usr/bin/env python3
"""Tunnel statuses in the Panel (owner 2026-10-12).

- A tunnel the owner switched off is the owner's choice: no warning, no bell, a grey
  «Выключен»; the Overview counts only switched-on tunnels; all off - «VPN выключен».
- A tunnel the VPN agent switched off is a warning in the bell: when and why, the sites
  go direct, the agent turns it back on.
- A switched-on tunnel that is not connected is a warning, as before.
- A VWARD engine's tunnel whose settings are gone (USB stick formatted, owner 2026-10-18):
  «Нет настроек», and the agent's switch-off of it says why.
"""
import json
import re
import shutil
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
JS = (ROOT / "web/assets/vward-console.js").read_text(encoding="utf-8")


def fail(msg):
    raise SystemExit(f"CONSOLE_TUNNEL_STATUS=FAIL: {msg}")


if not shutil.which("node"):
    print("CONSOLE_TUNNEL_STATUS=SKIPPED (node not found)")
    sys.exit(0)


def grab(start, end="\n}\n"):
    i = JS.index(start)
    return JS[i:JS.index(end, i) + len(end)]


def line(start):
    i = JS.index(start)
    return JS[i:JS.index("\n", i) + 1]


code = "".join([
    line("const isTrue = "), line("const tunnelModuleState = "), line("const vlessOf = "), line("const awgOf = "),
    grab("const tunLost = ", "\n};\n"), line("const tunNow = "), line("const FO_WHY = "), line("const foText = "), grab("const tunPill = ", "];\n"), line("const tunGuardOff = "),
    line("const tunOff = "), line("const viaIs = "), line("const defaultTunnelUnavailable = "),
    grab("function tunDupAddresses("), grab("function vpnSummary() {"), grab("function updateSummary() {"),
    grab("function visibleLists() {"), grab("function routeSummary() {"), line("const compsOff = "), line("const compsOffUnexpected = "),
    grab("function adsStatusKey() {"), grab("function legacyAdsPresent() {"), grab("function notifications() {"), grab("function cardData(id) {"),
])
harness = """
let current = 'overview', STATUS = null; const S = { errors: {}, lists: null, loadedAt: {}, cached: {} };
const st = () => STATUS || {}; const prof = () => ({ tunnel_interface: 'OpkgTun2' }); const plat = () => ({});
const tunLabel = n => n; const fmtTime = t => 'T' + t; const num = v => v == null ? null : Number(v); const fmtKB = v => v; const fmtInt = v => v;
const TUNBUSY = {}, TUNUP = {}; const TUN_BUSY = { up: 'Включение', down: 'Выключение', restart: 'Перезапуск' };
const phaseText = v => v; const plural = (n, a) => a; const comp = () => null; const awgLost = () => []; const tunUseExtra = () => 0; const durText = v => v; const fmtSpeed = v => v;
""" + code + """
const T = (name, connected, state) => ({ name, description: name, connected: connected ? 'yes' : 'no', state });
const run = wg => { STATUS = { wg }; S.status = STATUS; return { notes: notifications().map(n => n.title + ' | ' + n.text), card: cardData('vpn'), pills: (wg.interfaces || []).map(t => tunPill(t).join(':')) }; };
const out = {
  ownerOff: run({ interfaces: [T('OpkgTun0', false, 'down'), T('OpkgTun2', true, 'up'), T('Wireguard0', false, 'down')] }),
  allOff: run({ interfaces: [T('OpkgTun0', false, 'down'), T('OpkgTun2', false, 'down')] }),
  silent: run({ interfaces: [T('OpkgTun0', false, 'down'), T('OpkgTun2', false, 'up')] }),
  agentOff: run({ interfaces: [T('OpkgTun0', false, 'down'), T('OpkgTun2', false, 'down')], failopen_active: true, failopen_at: 1791770000, failopen_reason: ['silent', 'restart_servers', 'no_fallback'] }),
};
// Switched in place: what is going on, then «Подключение» until the server answers.
TUNBUSY.OpkgTun0 = 'down'; out.busy = run({ interfaces: [T('OpkgTun0', true, 'up')] }).pills; delete TUNBUSY.OpkgTun0;
// Settings gone: an OpkgTun no engine holds (the engines answered: S.awg).
S.awg = { tunnels: [{ name: 'OpkgTun0' }], vless: { tunnels: [] } };
const L = (name, state) => Object.assign(T(name, false, state), { type: 'opkgtun' });
out.lost = run({ interfaces: [L('OpkgTun0', 'down'), L('OpkgTun1', 'down'), L('OpkgTun2', 'down')], failopen_active: true, failopen_reason: ['silent'] });
// A connected tunnel has its program, whatever the engines' answer (cut short by a slow Keenetic).
out.alive = run({ interfaces: [Object.assign(L('OpkgTun3', 'up'), { connected: 'yes', link: 'up' })] }).pills;
S.awgOverview = { ok: true, tunnels: [], vless: { tunnels: [{ name: 'OpkgTun1' }] } };
out.summary = [tunLost(L('OpkgTun1', 'up')), tunLost(L('OpkgTun2', 'up'))];
current = 'vpn'; out.detail = tunLost(L('OpkgTun1', 'up')); current = 'overview'; delete S.awgOverview;
// The engines' answer missing: nothing is called lost.
S.awg = { tunnels: [] }; out.unknown = run({ interfaces: [L('OpkgTun1', 'up')] }).pills;
delete S.awg;
TUNUP.OpkgTun0 = 1; out.connecting = run({ interfaces: [T('OpkgTun0', false, 'up')] }).pills; delete TUNUP.OpkgTun0;
S.ads = { paused: false }; S.loadedAt.ads = 10;
S.adsOverview = { paused: true }; S.loadedAt.adsOverview = 20;
out.adsPaused = notifications().some(n => n.title === 'Блокировка рекламы на паузе');
console.log(JSON.stringify(out));
"""
r = subprocess.run(["node", "-e", harness], capture_output=True, text=True, timeout=30)
if r.returncode != 0:
    fail(r.stderr[-1200:])
o = json.loads(r.stdout)

if not o["adsPaused"]:
    fail("the bell uses the newer Ads summary for the pause notification")

if o["busy"] != [":Выключение"] or o["connecting"] != [":Подключение"]:
    fail(f"the status while switching: {o['busy']} {o['connecting']}")
# Switched off by the owner: quiet; only switched-on tunnels counted.
if o["ownerOff"]["notes"] or o["ownerOff"]["card"]["pill"] != ["ok", "Работает"] or o["ownerOff"]["card"]["value"] != "1 из 1" or "ещё 2 выключен" not in o["ownerOff"]["card"]["sub"]:
    fail(f"tunnels the owner switched off are no fault: {o['ownerOff']}")
if o["ownerOff"]["pills"] != [":Выключен", "ok:В сети", ":Выключен"]:
    fail(f"«Выключен» is grey: {o['ownerOff']['pills']}")
if o["allOff"]["notes"] or o["allOff"]["card"]["value"] != "Выключен" or o["allOff"]["card"]["pill"] != ["", "Выключен"]:
    fail(f"every tunnel off by the owner: «VPN выключен», no warning: {o['allOff']}")
# Switched on and silent: a warning, as before.
if not any(n.startswith("VPN не в сети") or n.startswith("Не все туннели в сети") for n in o["silent"]["notes"]) or o["silent"]["card"]["pill"] != ["warn", "Внимание"] or o["silent"]["card"]["value"] != "0 из 1":
    fail(f"a switched-on tunnel that is not connected warns: {o['silent']}")
# Switched off by the VPN agent: the bell says when and why, once.
ag = [n for n in o["agentOff"]["notes"] if "агентом VPN" in n]
if len(ag) != 1 or "T1791770000000" not in ag[0] or "другие серверы подписки не помогли" not in ag[0] or "включит его сам" not in ag[0]:
    fail(f"the agent's switch-off: when and why: {o['agentOff']['notes']}")
if any("не в сети" in n.lower() for n in o["agentOff"]["notes"]) or o["agentOff"]["pills"][1] != "warn:Выключен агентом":
    fail(f"the agent's switch-off is told once, as such: {o['agentOff']}")
if o["lost"]["pills"] != [":Выключен", "warn:Нет настроек", "warn:Нет настроек"]:
    fail(f"a tunnel without its settings says so: {o['lost']['pills']}")
if o["alive"] != ["ok:В сети"] or "warn:Нет настроек" in o["unknown"]:
    fail(f"a connected tunnel, or one the engines did not report on, is not «Нет настроек»: {o['alive']} {o['unknown']}")
if o["summary"] != [False, True] or o["detail"] is not True:
    fail("the Overview uses the module summary without replacing the VPN page's detailed state")
if not any("настройки туннеля не найдены" in n for n in o["lost"]["notes"]):
    fail(f"the agent's switch-off of a tunnel without settings says why: {o['lost']['notes']}")
print("CONSOLE_TUNNEL_STATUS=PASS")
