#!/usr/bin/env python3
"""«Домены → Проверка адреса»: after the check the Panel offers every way a domain can go -
through VPN, through Smart DNS, directly, or blocked in AdGuard Home - marks the current one,
and a choice takes the steps it needs (Smart DNS and VPN exclude each other; directly takes
the domain out of VWARD's lists and excludes it from lists sent into a tunnel)."""

import json
import subprocess
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
JS = (ROOT / "web/assets/vward-console.js").read_text()
API = (ROOT / "web/cgi-bin/api.cgi").read_text()


def fail(message: str) -> None:
    raise SystemExit(f"CONSOLE_SITE_DO=FAIL: {message}")


def piece(start, end):
    a = JS.index(start)
    return JS[a:JS.index(end, a)]


script = "\n".join([
    piece("const esc =", "\n"), piece("const BTN_ICONS =", "\nconst btn =") + "\n", piece("const btn =", "\n"), piece("function confirmBox(", "\nfunction resultBox"),
    piece("const choicePrev = {};", "\nfunction segPick("),
    piece("const hasDom", "async function siteCheck("),
    piece("function legacyAdsDNS()", "\n\nconst CHAIN_WHY"),
]) + r"""
const ico = () => '', errText = x => x.error || 'ошибка', render = () => {};
let confirm = null, calls = [], S, RPROBE, CFG;
const cfgOk = () => true, cfgRoute = () => CFG, st = () => ({ wg: { interfaces: [{ name: 'Wireguard0' }] } }), prof = () => ({ tunnel_interface: 'Wireguard0' });
const apiPost = async (api, f) => { calls.push(api + ':' + (f.op === 'agh' ? 'agh ' + f.value + ' ' + f.kind : f.op + ' ' + (f.action || '') + (f.target && f.op === 'list-domain' ? ' ' + f.target : ''))); return { ok: true }; };
const load = async () => {};
const siteCheck = async d => { RPROBE = { value: d, x: RPROBE.x, b: RPROBE.b }; };
function setup(d, o) {
  CFG = { group: o.nogroup ? '' : 'domain-list0', domains: o.mine ? [d] : [], force_vpn: [], adaptive: o.adaptive ? [d] : [] };
  S = { status: { services: {adguard_installed:true, adguard:true, components:[{id:'dns-mode', state:o.native ? 'native' : 'agh'}]} },
        cached: {}, errors: {},
        lists: { smartdns_domains: o.smart ? [o.smart] : ['claude.ai'], smartdns_sources: { adguard: ['claude.ai'] },
                 lists: [{ name: 'domain-list3', description: 'Google', domains: o.own ? [d] : ['google.com'] }] } };
  RPROBE = { value: d, x: { ok: true, type: 'domain', value: d, adaptive_auto: false, names: {},
                            routes: (o.routes || []).map(g => ({ group: g, interface: 'Wireguard0' })) },
             b: { ok: true, blocked: !!(o.blocked || o.listBlocked), user_block: !!o.blocked } };
  calls = [];
}
(async () => {
  const out = {};
  setup('gemini.google.com', { mine: true, routes: ['domain-list0'] });
  out.html = siteDoText(RPROBE);
  await siteDo('smart', 'gemini.google.com'); out.smart = calls;
  setup('gemini.google.com', { smart: 'gemini.google.com' });
  out.htmlSmart = siteDoText(RPROBE);
  await siteDo('vpn', 'gemini.google.com'); out.vpn = calls;
  setup('mail.google.com', { routes: ['domain-list3'], adaptive: true });
  await siteDo('direct', 'mail.google.com'); out.direct = calls;
  setup('google.com', { routes: ['domain-list3'], own: true });
  await siteDo('direct', 'google.com'); out.directOwn = calls;
  setup('x.com', { blocked: true });
  out.htmlBlocked = siteDoText(RPROBE);
  await siteDo('direct', 'x.com'); out.unblock = calls;
  setup('x.com', {});
  await siteDo('block', 'x.com'); out.block = calls; out.did = RPROBE.did.map(x => x.text);
  confirm = { id: 'site-block' }; out.htmlConfirm = siteDoText(RPROBE); confirm = null;
  setup('x.com', { listBlocked: true });
  out.htmlLegacyHint = siteDoText(RPROBE);
  setup('x.com', { native: true, blocked: true, routes: ['domain-list3'] });
  confirm = { id: 'site-block' };
  out.htmlNative = siteDoText(RPROBE); confirm = null;
  await siteDo('block', 'x.com');
  await siteDo('unblock', 'x.com'); out.nativeDenied = calls.slice();
  await siteDo('direct', 'x.com'); out.nativeDirect = calls;
  // No list for «Мои домены»: nothing is written and the owner is told (claude.ai, 12.11.2026).
  setup('claude.ai', { nogroup: true });
  await siteDo('vpn', 'claude.ai'); out.nogroup = calls; out.nogroupDid = RPROBE.did.map(x => x.text);
  console.log(JSON.stringify(out));
})();
"""
r = subprocess.run(["node", "-e", script], text=True, capture_output=True)
if r.returncode:
    fail(r.stderr[-600:])
o = json.loads(r.stdout)
h = o["html"]
# One slider (owner 12.11.2026): «VPN | DoH | Провайдер | Блок», the current way checked; backend key remains smart.
for need in ('data-seg="site-do" data-v="vpn" aria-checked="true"', 'data-seg="site-do" data-v="smart" aria-checked="false">DoH</button>', ">Провайдер<", 'data-v="block"', "Как открывать"):
    if need not in h:
        fail(f"choices: {need!r} missing in {h}")
if 'data-v="smart" aria-checked="true"' not in o["htmlSmart"] or "Снять блокировку" not in o["htmlBlocked"]:
    fail("the current way is marked; a block of your own is lifted with «Разблокировать»")
if o["smart"] != ["config:route-domain remove", "config:smartdns-domain add"]:
    fail(f"Smart DNS takes the domain out of VPN first: {o['smart']}")
if o["vpn"] != ["config:smartdns-domain remove", "config:route-domain add"]:
    fail(f"VPN takes the domain out of Smart DNS first: {o['vpn']}")
if o["direct"] != ["config:adaptive remove", "config:list-domain exclude domain-list3"]:
    fail(f"directly: out of auto-selection, excluded from the list: {o['direct']}")
if o["directOwn"] != ["config:list-domain remove domain-list3"]:
    fail(f"a domain the list holds itself is removed from it: {o['directOwn']}")
if o["unblock"] != ["ads-control:agh remove block"]:
    fail(f"a blocked domain chosen directly is unblocked first: {o['unblock']}")
if o["block"] != ["ads-control:agh add block"] or not o["did"][0].startswith("x.com: блокировка в AdGuard Home добавлена"):
    fail(f"block: {o['block']} {o['did']}")
if o["nogroup"][-1:] != ["config:route-domain add"] or "список «VWARD»" not in " ".join(o["nogroupDid"]):
    fail(f"VPN without a list for «Мои домены»: into VWARD's own list on the router: {o['nogroup']} {o['nogroupDid']}")
if "станут недоступны для всех устройств сети" not in o["htmlConfirm"]:
    fail("blocking asks first")
if any(x in o["htmlNative"] for x in ('AdGuard', 'data-v="block"', 'Снять блокировку', 'site-block')):
    fail("recent or in-flight legacy state cannot show legacy controls in native")
if '>Провайдер<' not in o["htmlNative"] or o["nativeDenied"] or o["nativeDirect"] != ["config:list-domain exclude domain-list3"]:
    fail(f"native route actions must work without legacy writes: {o['nativeDenied']}, {o['nativeDirect']}")
if "Реклама → Проверка блокировки" not in o["htmlLegacyHint"]:
    fail("legacy users are directed to the actual blocking panel")
if "route-domain|force-vpn|adaptive|smartdns-domain) set --" not in API:
    fail("the API passes smartdns-domain to the helper")
for need in ("'site-block': c => siteDo('block', c.dom)", "a === 'site-do'", "apiGet('ads-view', { view: 'check', search: v })"):
    if need not in JS:
        fail(f"the Panel lacks {need!r}")
print("CONSOLE_SITE_DO=PASS")
