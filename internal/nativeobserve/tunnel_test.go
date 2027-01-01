package nativeobserve

import (
	"net/netip"
	"strings"
	"sync"
	"testing"
)

const ownFixture = `!
interface OpkgTun0
    description VWARD
    ip address 198.18.0.1 255.255.255.252
    security-level public
    ip tcp adjust-mss pmtu
    up
!
object-group fqdn Auto_Domains
 include example.invalid
!
dns-proxy
 route object-group Auto_Domains OpkgTun0 auto
!
`

func fixtureInput(raw string) TunnelInput {
	return TunnelInput{Raw: raw, NativeName: "OpkgTun0", LocalName: "opkgtun0"}
}

func TestTunnelFixtureParity(t *testing.T) {
	foreign := "interface Wireguard0\n    description Synthetic\n    ip address 198.18.0.2/32\n    up\n!\n"
	for _, tc := range []struct {
		name, raw string
		checked, conflict, warn bool
	}{
		{"canonical", ownFixture, true, false, false},
		{"ownership-warning", strings.Replace(ownFixture, "description VWARD", "description Legacy existing", 1), true, false, true},
		{"foreign-overlap", ownFixture + foreign, false, true, false},
		{"unknown-route", ownFixture + "ip route 198.18.0.0/30 Unknown\n!\n", false, false, true},
		{"truncated", strings.TrimSuffix(ownFixture, "!\n"), false, false, true},
		{"empty", "", false, false, true},
		{"crlf", strings.ReplaceAll(ownFixture, "\n", "\r\n"), true, false, false},
		{"terminal-trailer", ownFixture + "\x1b[K", true, false, false},
		{"trailer-conflict", ownFixture + foreign + "\x1b[K", false, true, false},
		{"invalid-control", ownFixture + "\x1b[0m", false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := InspectNativeTunnel(fixtureInput(tc.raw))
			if r.Checked != tc.checked || (r.Conflict != "") != tc.conflict || (r.Warning != "") != tc.warn {
				t.Fatalf("unexpected synthetic parser result: %+v", r)
			}
		})
	}
}

func TestTunnelFixtureLocalExclusion(t *testing.T) {
	in := fixtureInput(ownFixture)
	in.Local = []LocalInterface{{Name: "opkgtun0", Prefixes: []netip.Prefix{netip.MustParsePrefix("198.18.0.1/30")}}}
	if r := InspectNativeTunnel(in); !r.Checked || r.Conflict != "" || r.Warning != "" {
		t.Fatal("own synthetic interface must be excluded")
	}
	in.Local[0].Name = "fixture-other"
	if r := InspectNativeTunnel(in); r.Conflict == "" {
		t.Fatal("foreign synthetic overlap not detected")
	}
}

func TestTunnelFixtureConcurrentDeterministic(t *testing.T) {
	in := fixtureInput(ownFixture)
	want := InspectNativeTunnel(in)
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if got := InspectNativeTunnel(in); got != want {
				t.Error("parallel synthetic parser mismatch")
			}
		}()
	}
	wg.Wait()
}
