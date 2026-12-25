package domaininventory

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestGlobalChainAssessmentNeverAuthorizes(t *testing.T) {
	raw := strings.Replace(nativeFrontFixture, " filter engine public\n filter profile MyFilter\n filter profile MyFilter dns53 upstream 127.0.0.1:65155\n filter assign interface profile Bridge0 MyFilter\n", "", 1)
	commonPorts := "rpc_port = 54321\ndns_tcp_port = 53\ndns_udp_port = 53\n"
	for _, tc := range []struct {
		name, extra, ports, want string
		pairErr, providerErr     bool
		global, foreign          int
	}{
		{"clean", "", commonPorts, "native_fallback_and_fqdn_contract_unverified", false, false, 0, 0},
		{"exact", "ip name-server 127.0.0.1:65155\n!\n", commonPorts, "existing_global_row_ownership_and_fallback_unverified", false, false, 1, 0},
		{"duplicate", "ip name-server 127.0.0.1:65155\nip name-server 127.0.0.1:65155\n!\n", commonPorts, "duplicate_global_row", false, false, 2, 0},
		{"foreign", "ip name-server 192.168.1.1:65053\n!\n", commonPorts, "mixed_or_foreign_native_dns", false, false, 0, 1},
		{"scope", "ip name-server 127.0.0.1:65155 on Bridge0\n!\n", commonPorts, "mixed_or_foreign_native_dns", false, false, 0, 1},
		{"mixed", "ip name-server 127.0.0.1:65155\nip name-server 192.168.1.1:65153 youtube.com\n!\n", commonPorts, "mixed_or_foreign_native_dns", false, false, 1, 1},
		{"profiles", "dns-proxy\n filter engine public\n!\n", commonPorts, "mixed_or_foreign_native_dns", false, false, 0, 0},
		{"readback", "", commonPorts, "running_saved_unverified", true, false, 0, 0},
		{"boot_without_opt", "", commonPorts, "running_saved_unverified", true, true, 0, 0},
		{"unknown_port", "", strings.Replace(commonPorts, "= 53", "= 54", 1), "stock_port53_config_unverified", false, false, 0, 0},
		{"provider_missing", "", commonPorts, "provider_sources_unverified", false, true, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			out := assessGlobalChain(context.Background(), func(context.Context) (string, error) {
				calls++
				if tc.pairErr {
					return "", errors.New("read error")
				}
				return raw + tc.extra, nil
			}, func(context.Context) (string, error) { calls++; return tc.ports, nil }, func(context.Context) (frontDHCP, error) {
				calls++
				if tc.providerErr {
					return frontDHCP{}, errors.New("unknown")
				}
				return parseFrontDHCP(nativeDHCPFixture)
			})
			if out.State != "hold" || out.WriteAuthorized || out.NativePort53Observed || out.OwnershipVerified || out.ProviderPathVerified || out.RecoveryAction != "preserve_native" || out.Reason != tc.want || out.ExactGlobalRows != tc.global || out.ScopedOrForeignRows != tc.foreign || (tc.pairErr && calls != 1) || (!tc.pairErr && calls != 3) {
				t.Fatalf("%+v calls=%d", out, calls)
			}
		})
	}
}
func TestStockPortsRequiresBothExactlyOnce(t *testing.T) {
	for _, s := range []string{"dns_tcp_port = 53\n", "dns_tcp_port = 53\ndns_udp_port = 53\ndns_udp_port = 53", "dns_tcp_port = 53\ndns_udp_port = 53 53"} {
		if stockPorts53(s) {
			t.Fatal(s)
		}
	}
}

func TestLegacyEndpointRowsNoDroppedOrAmbiguousScope(t *testing.T) {
	raw := nativeFrontFixture
	ep := "192.168.1.1:65053"
	for _, tc := range []struct {
		name, extra string
		want        int
		bad         bool
	}{
		{"zero", "", 0, false},
		{"one", "ip name-server " + ep + "\n!\n", 1, false},
		{"duplicate", "ip name-server " + ep + "\nip name-server " + ep + "\n!\n", 2, false},
		{"sameEndpointDomain", "ip name-server " + ep + "\nip name-server " + ep + " foreign.example\n!\n", 2, false},
		{"otherEndpoint", "ip name-server 127.0.0.1:65155\n!\n", 0, false},
		{"interface", "ip name-server " + ep + " on Bridge0\n!\n", 0, true},
		{"qualifier", "ip name-server " + ep + " foreign.example on Bridge0\n!\n", 0, true},
		{"malformed", "ip name-server 192.168.1.1:065053\n!\n", 0, true},
		{"negative", "no ip name-server " + ep + "\n!\n", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, e := legacyEndpointRows(raw+tc.extra, ep)
			if (e != nil) != tc.bad || len(got) != tc.want {
				t.Fatalf("rows=%v err=%v", got, e)
			}
		})
	}
	if _, e := legacyEndpointRows(raw, "127.0.0.1:65155"); e == nil {
		t.Fatal("reserved endpoint")
	}
}

func TestGlobalChainLANExactCandidateNeverAuthorizes(t *testing.T) {
	raw := strings.Replace(nativeFrontFixture, " filter engine public\n filter profile MyFilter\n filter profile MyFilter dns53 upstream 127.0.0.1:65155\n filter assign interface profile Bridge0 MyFilter\n", "", 1)
	ep := "192.168.1.1:65155"
	calls := 0
	pair := func(context.Context) (string, error) { calls++; return raw + "ip name-server " + ep + "\n!\n", nil }
	ports := func(context.Context) (string, error) { return "dns_tcp_port = 53\ndns_udp_port = 53\n", nil }
	provider := func(context.Context) (frontDHCP, error) { return parseFrontDHCP(nativeDHCPFixture) }
	out := assessGlobalChainAt(context.Background(), ep, pair, ports, provider)
	if out.Endpoint != ep || out.ExactGlobalRows != 1 || out.ScopedOrForeignRows != 0 || out.State != "hold" || out.WriteAuthorized || out.NativePort53Observed || out.OwnershipVerified || out.ProviderPathVerified || out.RecoveryAction != "preserve_native" {
		t.Fatalf("%+v", out)
	}
	for _, bad := range []string{"192.168.1.1:53", "8.8.8.8:65155", "0.0.0.0:65155", "[::ffff:192.168.1.1]:65155", "192.168.1.1:065155"} {
		out = assessGlobalChainAt(context.Background(), bad, pair, ports, provider)
		if out.State != "hold" || out.Reason != "invalid_endpoint" || out.WriteAuthorized || calls != 1 {
			t.Fatalf("%s: %+v calls=%d", bad, out, calls)
		}
	}
}
