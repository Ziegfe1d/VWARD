# dnsproxy source provenance

VWARD ADS uses AdGuardTeam/dnsproxy v0.76.2 (Apache-2.0; license in `dnsproxy/LICENSE`). The included module is the pinned upstream module with `upstream/doh.go` and `upstream/upstream.go` changed. The patch is `dnsproxy-vward.patch`; there is no separate runtime DNS service introduced.

- Upstream Go module checksum: `h1:Az8r9mHaI4Tmz/Hs6xh8/GRs76gW578qxDBtBhH7oZc=`.
- Original module zip SHA-256: `8ed25e5a7630754732f13881fb7e94fc6a175358586fdb06b7af85bd0dc59c27`.
- Original `upstream/doh.go` SHA-256: `8bd6428f15c1fc57c3a4fc953557e73bdba850e9479dfa0b7d0a8933e3f80a43`.
- Patched `upstream/doh.go` SHA-256: `08bf0e226bc656525e9338fc0efc1eaf5107008d454d48938bc55e970b84dbaa`.
- Original `upstream/upstream.go` SHA-256: `8da725e7a3c063367ff493dbb898eb2e603080729f2d80ca8ef15c73c7e4a7b5`.
- Patched `upstream/upstream.go` SHA-256: `ad8943fe9063c5779d64e081cc3920b009c534870015a20b3cd2a24e14abddcd`.
- Modified files carry an explicit VWARD notice under Apache-2.0 §4(b).
- Official handshake timeout correction: https://github.com/AdguardTeam/dnsproxy/issues/533 and https://github.com/AdguardTeam/dnsproxy/pull/534, incorporated by upstream commit bc7deff and released in v0.87.1.
- VWARD-specific mitigation: close idle connections on the actual retired H1/H2 client, drain on completing in-flight queries, avoid redundant resets of already retired H1/H2 clients, and limit idle connections to 30 seconds. No plaintext fallback, listener, or tunnel changes.

- Complete patch SHA-256: `9b04cd8e5908da2a6ae20e09a2b3e9d4a6f1a3b76feac3dbbbcbfda3b54e5eaf`.

## 1.0.11 ADS sequential fallback
Small local opt-in DisableDoHRetry in upstream.Options and dnsOverHTTPS. Default false preserves upstream behavior; VWARD ADS opts in because the single primary's timed-out request should proceed promptly to its encrypted reserve rather than repeat up to three HTTP attempts. The transport retirement path remains active. Unit test uses a local TLS server, warms the upstream, forces a timeout, checks exactly one call and verifies recovery. No new daemon or thread is introduced.

## 1.0.12 DoH resilience
Bound decompressed DNS response at DNS MaxMsgSize+1, reject non-success statuses before reading a body, forbid redirects for ADS one-attempt mode, allow up to four active H1 connections with retained idle bound of two. Tests with actual synthetic TLS demonstrate body-limit, redirect and two independent stalled-peer isolation. No new resolver or daemon.
