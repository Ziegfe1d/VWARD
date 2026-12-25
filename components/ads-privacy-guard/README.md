# VWARD Ads & Privacy Guard

Component ID: `ads-privacy-guard`

Назначение: обнаруживать рекламные/трекерные домены, которые прошли текущую
фильтрацию AdGuard Home, и формировать отдельный управляемый VWARD block set с
консервативным evidence policy.

## Runtime targets

- `/opt/bin/vward-ads-privacy-guard.sh`
- `/opt/bin/vward-ads-privacy-sources-update.sh`
- `/opt/bin/vward-ads-privacy-publish.sh`
- `/opt/bin/vward-ads-privacy-probe.sh`
- `/opt/bin/vward-ads-privacy-control.sh`
- `/opt/bin/vward-ads-privacy-health.sh`
- `/opt/share/vward/ads-privacy-guard/vward-ads-privacy-common.sh`
- `/opt/share/vward/ads-privacy-guard/source-registry.json`
- `/opt/share/vward/ads-privacy-guard/trust-core.tsv`

## Local config/state

Local config (preserved across updates):

- `/opt/etc/vward/ads-privacy-guard/ads-privacy-guard.conf`
- `/opt/etc/vward/ads-privacy-guard/allowlist.tsv`
- `/opt/etc/vward/ads-privacy-guard/denylist.tsv`

Persistent state:

- `/opt/var/lib/vward/ads-privacy-guard/sources/*.domains`
- `/opt/var/lib/vward/ads-privacy-guard/verdicts.tsv`
- `/opt/var/lib/vward/ads-privacy-guard/review.tsv`
- `/opt/var/lib/vward/ads-privacy-guard/generated/vward-ads-privacy-guard.rules`

Logs/backups:

- `/opt/var/log/vward-ads-privacy-guard.log`
- `/opt/var/backups/vward/ads-privacy-guard/`

## State format

`verdicts.tsv`:

```text
domain|verdict|action|confidence|first_seen|last_seen|next_check_epoch|reason|evidence
```

`verdict`:

- `BLOCK`
- `SUSPECT`
- `ALLOW`
- `TRUST`

`action`:

- `BLOCK` - домен находится в генерируемом filter set;
- `NONE` - блокировка не применяется.

Разделение verdict/action позволяет оставить ранее заблокированный домен в блоке,
если его evidence исчезло и требуется повторная проверка.

## Candidate v6 runtime control

Additional scripts:

- `vward-ads-privacy-scheduler.sh` - single lightweight owner for manual/scheduled/dynamic timing and source refresh;
- `vward-ads-privacy-settings.sh` - validated Panel-safe settings transaction;
- `vward-ads-privacy-control.sh pause|resume|status` - persistent pause and runtime visibility.

The active VWARD cron calls only the scheduler once per minute. In dynamic mode the classifier
runs only when the persisted AGH query log changed and resource gates pass. This is
intentional to keep CPU/I/O low on router-class hardware.

### DNS of every device through AdGuard Home

`vward-ads-privacy-dns-guard.sh` (off by default, switches on the Ads page):
- `enforce`: every DNS query from the LAN subnet on port 53, to any server, is
  DNAT-ed to AdGuard Home's DNS address (`dns.port` of AdGuardHome.yaml); queries to
  the router itself go on to the rules already there. Chain `VWARD_DNS` (nat).
- `bypass`: DoT/DoQ (853) refused from the LAN, 443 refused to well-known DoH
  addresses, HaGeZi's Encrypted DNS list added to (or switched off in) AdGuard Home.
  Chain `VWARD_DNS_FWD` (filter, FORWARD). REJECT, DROP where the kernel has no REJECT.
- exclusions by MAC, mapped to current addresses through RCI; when Keenetic does not
  answer the rules are left as they are, so an excluded device is never redirected.
- nothing can be switched on while an upstream of AdGuard Home is plain DNS
  (Smart DNS rows `[/domain/]...` aside): every device would then be read by the ISP.
- fail-safe: while AdGuard Home's DNS port is closed the redirect is taken off.
- `/opt/etc/ndm/netfilter.d/060-vward-dns-guard.sh` puts the rules back when
  Keenetic rebuilds its firewall; the scheduler reconciles every minute (no process
  when the guard is off).

### Legacy reverse DNS relay (cleanup only)

Keenetic learns FQDN routing addresses from DNS answers passing through its DNS.
The old experimental AGH → Keenetic LAN:53 → AGH relay attempted to recover
this path for direct AGH clients. The dedicated router client and a successful
pre-insertion upstream probe did not prevent the observed proxy-loop failure
of 2026-09-27. The reverse row is no longer created by `on`, `apply` or `tick`.
The legacy switch records requested intent in `route-dns.requested`, never
reports the reverse relay active (`enabled=0`), and reports explicit status.
The historical `route-dns.enabled` guard remains until absence of the reverse
row is observed; only then does the existing fallback policy resume. If an old
failed `off` already removed the guard but left a corroborated old generated row, cleanup
restores that effective guard without enabling owner intent. Explicit off
persists before cleanup, so a failed cleanup cannot restore that intent.

Cleanup withdraws a single old generated row only when the complete current
native routed scope, the exact old generation, and the dedicated AGH client's
IDs/upstreams/cache settings agree. It uses the existing shared AGH control
lock (which serializes VWARD, not independent AGH API clients), fresh native
and API readback immediately before the unconditional AGH API POST, and a
post-write exact readback. There is no server-side conditional write; concurrent
external changes cannot be guaranteed atomic. A lost ACK
is not a reason to reinstall the dangerous row. Unknown or changed rows are
held, not deleted; other upstreams and device settings are retained. The old
dedicated client remains untouched because deleting it by name is not proven
safe. The scheduler does not repeat completed cleanup or poll native config
when no candidate exists. This migration removes the known legacy recursion;
it does not activate a new DNS frontend or prove the independent native route
learning and current VWARD DNS integration.

The legacy DNS guard also checks the same reversal risk before either periodic
or planned restoration of AGH as a native upstream. Main/fallback, active
bootstrap/PTR, domain rows (including a dedicated client) and client upstreams
back to native DNS refuse restoration. Unknown or file-backed configuration
and unavailable local address inventory hold restoration; idle bootstrap and
explicitly disabled private PTR resolvers do not block a verified ordinary
restore. This pre-write gate does not tear down an existing working chain
merely because a conditional setting exists.

### Device names in AdGuard Home

`vward-ads-privacy-clients.sh` names in AdGuard Home the devices Keenetic has
registered and sees online (RCI `show/ip/hotspot`), through the clients API
(`/control/clients/add|update`): no restart, no DNS gap. A client is matched
by MAC, else by an IP-only entry; its name and address follow Keenetic, its
other ids and settings stay. An address that moved to another device is taken
from the old client first. Nothing is deleted. The scheduler calls it every
minute; with the same devices it makes no AdGuard Home call (a full pass once
an hour). It stays idle while `agh-keenetic-clients-sync.sh` (the old script
that rewrites AdGuardHome.yaml with a restart) is in root's crontab. Switch:
`clients-sync.disabled` in the config directory; status in
`/tmp/vward-ads-clients.status`.


## Optional HTTPS Content Guard

Candidate v6 includes `vward-ads-privacy-https.sh` and a provider adapter for 3proxy
SSLPlugin/PCREPlugin. The HTTPS branch is OFF by default, explicit-proxy only, uses a
local CA and generated PAC, and never changes iptables/NAT. Local HTTPS config and CA
material live under `/opt/etc/vward/ads-privacy-guard/https` and are preserved across
updates. See `docs/HTTPS_CONTENT_GUARD.md`.
