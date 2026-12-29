package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"
)

func syntheticVPNSubscription(n int) []byte {
	var b strings.Builder
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "vless://11111111-1111-1111-1111-111111111111@fixture%d.example:443?security=tls&type=xhttp&path=%%2Fstream&mode=auto&extra=%%7B%%22nested%%22%%3A%%5B1%%2Ctrue%%2C%%22sample%%22%%5D%%7D#DE%%20Node%%20%d\n", i, i)
	}
	return []byte(b.String())
}
func TestVPNSubscriptionAllocationBudget(t *testing.T) {
	b := syntheticVPNSubscription(100)
	a := testing.AllocsPerRun(10, func() {
		got, e := parseSubscription(b)
		if e != nil || len(got) != 100 {
			panic("parse failed")
		}
	})
	t.Logf("allocations per 100 nodes=%.0f", a)
	if a > 7500 {
		t.Fatalf("allocated %.0f times, budget 7500", a)
	}
}
func BenchmarkVPNSubscriptionParse(b *testing.B) {
	for _, n := range []int{100, 1000, 5000} {
		raw := syntheticVPNSubscription(n)
		for _, encoded := range []bool{false, true} {
			payload := raw
			if encoded {
				payload = []byte(base64.StdEncoding.EncodeToString(raw))
			}
			b.Run(fmt.Sprintf("%d/base64=%v", n, encoded), func(b *testing.B) {
				b.ReportAllocs()
				b.SetBytes(int64(len(payload)))
				for i := 0; i < b.N; i++ {
					got, e := parseSubscription(payload)
					if e != nil || len(got) != n {
						b.Fatal(e)
					}
				}
			})
		}
	}
}

// Import and selected-node JSON generation must agree for all supported
// transports and security modes, including malformed XHTTP extra objects.
func TestVPNSubscriptionValidationParity(t *testing.T) {
	digest := sha256.New()
	valid := 0
	invalid := 0
	for _, host := range []string{"localhost", "example.net", "[2001:db8::1]"} {
		for _, typ := range []string{"tcp", "raw", "ws", "httpupgrade", "grpc", "xhttp", "quic", ""} {
			for _, sec := range []string{"none", "tls", "reality", "bad", ""} {
				for _, extra := range []string{"", `{"a":[1,true,null,"x"],"b":{"z":2}}`, `[]`, `{"a":1e999}`, `null`, `{"a":"\ud800"}`, `{"a":`} {
					q := url.Values{"type": {typ}, "security": {sec}, "sni": {"fixture.example"}, "pbk": {"fixture-key"}, "extra": {extra}}
					u := &url.URL{Scheme: "vless", User: url.User("11111111-1111-1111-1111-111111111111"), Host: host + ":443", RawQuery: q.Encode(), Fragment: "DE One"}
					n := node{Name: u.Fragment, Country: "DE", Host: u.Hostname(), ID: u.User.Username(), Port: 443, Q: q}
					cfg, err := xrayConfig(n, "opkgtun0", "eth3", 17801)
					got, parseErr := parseSubscription([]byte(u.String()))
					if (err == nil) != (parseErr == nil) {
						t.Fatalf("validation mismatch host %q type %q security %q extra %q: build %v parse %v", host, typ, sec, extra, err, parseErr)
					}
					if err == nil {
						valid++
						digest.Write(cfg)
						digest.Write([]byte{0})
					} else {
						invalid++
						digest.Write([]byte(err.Error()))
						digest.Write([]byte{0})
					}
					if err == nil && (len(got) != 1 || !json.Valid(cfg)) {
						t.Fatalf("valid config lost: %v", got)
					}
				}
			}
		}
	}

	got := fmt.Sprintf("%x", digest.Sum(nil))
	if got != "2b35685489ba0d53585b5c9291d45eee92f80cecfd6ab7ef482db234db6d0fee" || valid != 326 || invalid != 514 {
		t.Fatalf("legacy parity digest=%s valid=%d invalid=%d", got, valid, invalid)
	}
}
