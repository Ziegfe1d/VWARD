package main

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

func TestAuditXrayUnsupportedRealityTransport(t *testing.T) {
	for _, transport := range []string{"ws", "httpupgrade"} {
		n := node{Host: "node.example.net", Port: 443, ID: "11111111-1111-1111-1111-111111111111", Q: url.Values{"security": {"reality"}, "type": {transport}, "pbk": {"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}, "sni": {"example.net"}}}
		if _, e := xrayConfig(n, "opkgtun0", "eth3", 17801); e == nil {
			t.Errorf("accepted REALITY/%s rejected by Xray v26.12.22", transport)
		}
	}
}
func TestAuditXrayUnsupportedFlow(t *testing.T) {
	n := node{Host: "node.example.net", Port: 443, ID: "11111111-1111-1111-1111-111111111111", Q: url.Values{"security": {"tls"}, "type": {"tcp"}, "flow": {"xtls-rprx-direct"}}}
	if _, e := xrayConfig(n, "opkgtun0", "eth3", 17801); e == nil {
		t.Error("accepted unsupported legacy flow")
	}
}
func TestAuditXrayInvalidID(t *testing.T) {
	for _, id := range []string{strings.Repeat("x", 31), strings.Repeat("x", 37)} {
		n := node{Host: "node.example.net", Port: 443, ID: id, Q: url.Values{"security": {"none"}, "type": {"tcp"}}}
		if _, e := xrayConfig(n, "opkgtun0", "eth3", 17801); e == nil {
			t.Errorf("accepted invalid %d-byte ID", len(id))
		}
	}
}
func TestAuditPreserveXraySupported(t *testing.T) {
	for _, id := range []string{"custom-ID", strings.Repeat("a", 30), "11111111111111111111111111111111", "11111111-1111-1111-1111-111111111111"} {
		for _, typ := range []string{"tcp", "raw", "xhttp", "grpc"} {
			for _, flow := range []string{"", "xtls-rprx-vision", "xtls-rprx-vision-udp443"} {
				n := node{Host: "node.example.net", Port: 443, ID: id, Q: url.Values{"security": {"reality"}, "type": {typ}, "flow": {flow}, "pbk": {"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}, "sni": {"example.net"}}}
				b, e := xrayConfig(n, "opkgtun0", "eth3", 17801)
				if e != nil {
					t.Fatalf("%s/%s/%s: %v", id, typ, flow, e)
				}
				var cfg struct {
					Outbounds []struct {
						Settings struct {
							ID   string `json:"id"`
							Flow string `json:"flow"`
						} `json:"settings"`
					} `json:"outbounds"`
				}
				if e = json.Unmarshal(b, &cfg); e != nil || len(cfg.Outbounds) != 1 || cfg.Outbounds[0].Settings.ID != id || cfg.Outbounds[0].Settings.Flow != flow {
					t.Fatalf("ID/flow changed: %s %v", b, e)
				}
			}
		}
	}
	for _, typ := range []string{"ws", "httpupgrade", "xhttp"} {
		n := node{Host: "node.example.net", Port: 443, ID: "custom-ID", Q: url.Values{"security": {"tls"}, "type": {typ}}}
		if _, e := xrayConfig(n, "opkgtun0", "eth3", 17801); e != nil {
			t.Fatalf("TLS/%s: %v", typ, e)
		}
	}
}
