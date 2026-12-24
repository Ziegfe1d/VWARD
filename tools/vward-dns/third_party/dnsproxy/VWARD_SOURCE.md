# dnsproxy v0.76.2 source provenance

Upstream: https://github.com/AdguardTeam/dnsproxy/tree/v0.76.2 (Apache-2.0; original LICENSE and README retained).
The pinned Go module zip SHA-256 is `8ed25e5a7630754732f13881fb7e94fc6a175358586fdb06b7af85bd0dc59c27`, with canonical Go module checksum `h1:Az8r9mHaI4Tmz/Hs6xh8/GRs76gW578qxDBtBhH7oZc=` and go.mod checksum `h1:dUg1PVDa993/6Px+pN0rf45Yex8cXTwm4Bb81jax17o=` (unchanged in parent go.sum).
Copied all non-test Go source, LICENSE, README, go.mod, go.sum byte-for-byte from that module. Upstream tests, test fixtures and repository/packaging tooling are not required to build the dependency and are omitted. No binary or replacement DNS engine added.
VWARD modification is only the kernel packet-info evidence hook: retain the existing DNS parser/dispatch/goroutines/response path. Both IPv4 and IPv6 UDP already request FlagDst | FlagInterface; on Linux capture complete ancillary IP_PKTINFO/IPV6_PKTINFO metadata and expose the observed interface index and destination via DNSContext. Absent/truncated/duplicate/conflicting metadata remains zero/invalid. On other platforms observation remains unavailable. Existing UDPRead interface preserves original behavior.

Supplemental opt-in all-LAN binding adds three narrowly modified original source files (proxy/config.go, servertcp.go, serverudp.go): an optional plain DNS ListenConfig preserves default upstream behavior when nil and lets the existing VWARD listener bind exclusively to the explicitly admitted Linux interface. No other listener or protocol changes.
