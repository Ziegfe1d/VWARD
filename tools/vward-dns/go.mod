module github.com/Ziegfe1d/VWARD/tools/vward-dns

go 1.25.1

require (
	github.com/AdguardTeam/dnsproxy v0.76.2
	github.com/miekg/dns v1.1.66
)

require (
	github.com/AdguardTeam/golibs v0.34.1 // indirect
	github.com/ameshkov/dnscrypt/v2 v2.4.0 // indirect
	github.com/ameshkov/dnsstamps v1.0.3 // indirect
	github.com/beefsack/go-rate v0.0.0-20220214233405-116f4ca011a0 // indirect
	github.com/bluele/gcache v0.0.2 // indirect
	github.com/patrickmn/go-cache v2.1.0+incompatible // indirect
	github.com/quic-go/qpack v0.5.1 // indirect
	github.com/quic-go/quic-go v0.53.0 // indirect
	github.com/robfig/cron/v3 v3.0.1 // indirect
	go.uber.org/mock v0.5.2 // indirect
	golang.org/x/crypto v0.42.0 // indirect
	golang.org/x/exp v0.0.0-20250813145105-42675adae3e6 // indirect
	golang.org/x/mod v0.28.0 // indirect
	golang.org/x/net v0.44.0 // indirect
	golang.org/x/sync v0.17.0 // indirect
	golang.org/x/sys v0.36.0 // indirect
	golang.org/x/text v0.29.0 // indirect
	golang.org/x/tools v0.37.0 // indirect
	gonum.org/v1/gonum v0.16.0 // indirect
)

// Pinned same dnsproxy v0.76.2; only received kernel IFINDEX metadata is exposed.
replace github.com/AdguardTeam/dnsproxy => ./third_party/dnsproxy
