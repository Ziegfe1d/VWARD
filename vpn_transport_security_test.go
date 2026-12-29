package main

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

type plaintextCase struct {
	name, host, query string
	allowed           bool
}

var plaintextCases = []plaintextCase{
	{"public-name", "node.example.net", "", false},
	{"public-ip4", "203.0.113.12", "security=none", false},
	{"public-ip6", "2001:db8::12", "security=none", false},
	{"shared-carrier", "100.64.1.1", "security=none", false},
	{"private-ip4", "192.168.1.10", "security=none", true},
	{"private-10", "10.0.0.8", "", true},
	{"private-172", "172.31.0.2", "", true},
	{"loopback-ip4", "127.0.0.1", "", true},
	{"linklocal-ip4", "169.254.1.2", "", true},
	{"private-ip6", "fd00::1", "", true},
	{"loopback-ip6", "::1", "", true},
	{"linklocal-ip6", "fe80::1", "", true},
	{"mapped-private", "::ffff:192.168.1.10", "", true},
	{"mapped-public", "::ffff:203.0.113.12", "", false},
	{"private-lan", "node.lan", "", true},
	{"private-localdomain", "foo.localdomain", "", true},
	{"private-example", "a.example", "", true},
	{"private-invalid", "first.invalid", "", true},
	{"private-localhost", "sub.localhost", "", true},
	{"private-test", "sub.test", "", true},
	{"private-local", "host.local", "", true},
	{"private-homearpa", "host.home.arpa", "", true},
	{"private-internal", "HOST.INTERNAL.", "", true},
	{"private-dotless", "A-1", "", true},
	{"dotless-leading-digit", "1abc", "", false},
	{"dotless-trailing-hyphen", "abc-", "", false},
	{"private-lan-exact", "lan", "", true},
	{"lookalike", "notlan.example.net", "", false},
	{"suffix-boundary", "evil-local", "", true}, // valid dotless per exact upstream
	{"suffix-not-boundary", "host.notlocal", "", false},
	{"suffix-followed-public", "host.local.example.net", "", false},
	{"public-tls", "node.example.net", "security=tls", true},
	{"public-reality", "node.example.net", "security=reality&sni=front.example.net&pbk=CQAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", true},
	{"public-encrypted-admitted", "node.example.net", "security=none&encryption=mlkem768x25519plus.native.0rtt.CQAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", true}, // synthetic X25519 public basepoint; config-only, no network
}

func TestAuditXrayTransportSecurity(t *testing.T) {
	for i, tc := range plaintextCases {
		t.Run(tc.name, func(t *testing.T) {
			q, e := url.ParseQuery(tc.query)
			if e != nil {
				t.Fatal(e)
			}
			n := node{Name: "FI Node", Country: "FI", Host: tc.host, ID: "11111111-1111-1111-1111-111111111111", Port: 443, Q: q}
			cfg, e := xrayConfig(n, "opkgtun0", "eth3", 17801)
			if (e == nil) != tc.allowed {
				t.Errorf("allowed=%v expected=%v host=%q err=%v", e == nil, tc.allowed, tc.host, e)
			}
			if e == nil {
				if dir := os.Getenv("VWARD_PROFILE_MATRIX_DIR"); dir != "" {
					if e := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%02d-%s.json", i, tc.name)), cfg, 0600); e != nil {
						t.Fatal(e)
					}
				}
			}
		})
	}
}
func TestAuditSubscriptionSkipsIncompatiblePlaintext(t *testing.T) {
	const base = "vless://11111111-1111-1111-1111-111111111111@"
	bad := base + "node.example.net:443#FI%20Public"
	good := base + "node.example.net:443?security=tls#FI%20TLS"
	private := base + "host.home.arpa:443#DE%20Local"
	ns, e := parseSubscription([]byte(bad + "\n" + good + "\n" + private))
	if e != nil || len(ns) != 2 || ns[0].Name != "FI TLS" || ns[1].Name != "DE Local" {
		t.Fatalf("profile filtering mismatch: count=%d err=%v", len(ns), e)
	}
	if _, e = parseSubscription([]byte(bad)); e == nil {
		t.Fatal("only incompatible profile accepted")
	}
}
