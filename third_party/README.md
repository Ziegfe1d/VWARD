# dnsproxy source provenance

VWARD ADS uses AdGuardTeam/dnsproxy v0.76.2 (Apache-2.0; license in `dnsproxy/LICENSE`). The included module is the pinned upstream module with only `upstream/doh.go` changed. The patch is `dnsproxy-vward.patch`; there is no separate runtime DNS service introduced.

- Upstream Go module checksum: `h1:Az8r9mHaI4Tmz/Hs6xh8/GRs76gW578qxDBtBhH7oZc=`.
- Original module zip SHA-256: `8ed25e5a7630754732f13881fb7e94fc6a175358586fdb06b7af85bd0dc59c27`.
- Original `upstream/doh.go` SHA-256: `8bd6428f15c1fc57c3a4fc953557e73bdba850e9479dfa0b7d0a8933e3f80a43`.
- Patched `upstream/doh.go` SHA-256: `ffe5cbd92448e4edef81335f1198aaaeea11644a932348c4728e7156a157ac4e`.
- Official handshake timeout correction: https://github.com/AdguardTeam/dnsproxy/issues/533 and https://github.com/AdguardTeam/dnsproxy/pull/534, incorporated by upstream commit bc7deff and released in v0.87.1.
- VWARD-specific mitigation: close idle connections on the actual retired H1/H2 client, drain on completing in-flight queries, avoid redundant resets of already retired H1/H2 clients, and limit idle connections to 30 seconds. No plaintext fallback, listener, or tunnel changes.

## 1.0.11 ADS sequential fallback
Small local opt-in DisableDoHRetry in upstream.Options and dnsOverHTTPS. Default false preserves upstream behavior; VWARD ADS opts in because the single primary's timed-out request should proceed promptly to its encrypted reserve rather than repeat up to three HTTP attempts. The transport retirement path remains active. Unit test uses a local TLS server, warms the upstream, forces a timeout, checks exactly one call and verifies recovery. No new daemon or thread is introduced.

## 1.0.12 DoH resilience
Bound decompressed DNS response at DNS MaxMsgSize+1, reject non-success statuses before reading a body, forbid redirects for ADS one-attempt mode, allow up to four active H1 connections with retained idle bound of two. Tests with actual synthetic TLS demonstrate body-limit, redirect and two independent stalled-peer isolation. No new resolver or daemon.
