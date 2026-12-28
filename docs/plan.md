# VWARD 1.0.0 — план реализации

**Цель:** один небольшой Go daemon, не заменяющий штатный DNS или существующую маршрутизацию, с VLESS failover внутри выбранной страны и автоподбором доменов.
**Стек:** Go stdlib, Linux MIPSLE softfloat, Xray TUN, ndmc.
**Спецификация:** design.md.

- [ ] VPN: проверить парсинг подписки (plain/base64, флаг страны и недопустимые строки), Xray конфиг (single TUN, only VLESS, WAN interface), выбор кандидатов той же страны. Реализовать `vpn.go`, `vpn_test.go`.
- [ ] Route: fixture фактических native group/route строк, RU/существующая группа/новый домен; реализовать `route.go`, `route_test.go`. Не изменять чужие списки.
- [ ] Domains: unit DNS packet decoding and classification, TCP HTTPS via direct and Xray HTTP proxy using Go client, bounded sequential queue. `domains.go`, `domains_linux.go`, tests.
- [ ] Daemon/CLI: `main.go`, config and simple init runner; CLI help/status/country/next/stop; process restart only own Xray; local socket.
- [ ] Build `CGO_ENABLED=0 GOOS=linux GOARCH=mipsle GOMIPS=softfloat`, tests/size, verify executable; report independent runtime gate (real Keenetic and actual subscription unavailable). No old repository changes, releases or live router writes.
