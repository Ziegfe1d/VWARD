package main

import (
	"context"
	"fmt"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/miekg/dns"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"vward/internal/dnsfilter"
)

func TestADSIoTExactLocalIsolation(t *testing.T) {
	h := t.TempDir()
	base, _, e := adsParseDomains(strings.NewReader("ads.example.invalid\ntelemetry.base.invalid\n"), 100, 1)
	if e != nil {
		t.Fatal(e)
	}
	iot, _ := adsProfileByKind("iot")
	if p, e := adsExtraAt(iot, base, h); e != nil || adsBlocked(base, p, "telemetry.device.invalid", nil) {
		t.Fatalf("missing rules should preserve BASE: %v", e)
	}
	path := filepath.Join(h, "iot.rules")
	if e = os.WriteFile(path, []byte("# optional rules\nblock exact telemetry.device.invalid\nallow exact telemetry.base.invalid\n"), 0600); e != nil {
		t.Fatal(e)
	}
	for _, pr := range adsProfiles {
		ex, e := adsExtraAt(pr, base, h)
		if e != nil {
			t.Fatal(pr, e)
		}
		for _, check := range []struct {
			name string
			want bool
		}{{"telemetry.device.invalid", pr.label == "IOT"}, {"sub.telemetry.device.invalid", false}, {"telemetry.base.invalid", pr.label != "IOT"}, {"yandex.ru", false}, {"www.youtube.com", false}, {"ads.example.invalid", true}} {
			if got := adsBlocked(base, ex, check.name, nil); got != check.want {
				t.Fatalf("%s %s got %t want %t", pr.label, check.name, got, check.want)
			}
		}
	}
	ex, e := adsExtraAt(iot, base, h)
	if e != nil {
		t.Fatal(e)
	}
	global, e := dnsfilter.Parse(strings.NewReader("allow exact telemetry.device.invalid\nblock exact telemetry.base.invalid\n"))
	if e != nil {
		t.Fatal(e)
	}
	if adsBlockedWithCustom(base, ex, global, "telemetry.device.invalid", nil) || !adsBlockedWithCustom(base, ex, global, "telemetry.base.invalid", nil) {
		t.Fatal("global custom rules no longer take priority")
	}
	q := new(dns.Msg).SetQuestion("other.device.invalid.", dns.TypeA)
	answer := new(dns.Msg).SetReply(q)
	rr, _ := dns.NewRR("other.device.invalid. 60 IN CNAME telemetry.device.invalid.")
	answer.Answer = []dns.RR{rr}
	if !adsBlocked(base, ex, "other.device.invalid", answer) {
		t.Fatal("IoT-only alias target not blocked")
	}
	if adsPolicyConsensus(base, []*dnsfilter.Policy{nil, ex}, nil, "telemetry.device.invalid") {
		t.Fatal("IoT-only block incorrectly prevents all profiles' auto-domain discovery")
	}
	if adsPolicyConsensus(base, []*dnsfilter.Policy{nil, ex}, nil, "telemetry.base.invalid") {
		t.Fatal("IoT allow incorrectly suppressed auto-domain globally")
	}
}

func TestADSIoTExactLocalValidation(t *testing.T) {
	h := t.TempDir()
	path := filepath.Join(h, "iot.rules")
	iot, _ := adsProfileByKind("iot")
	b, _ := adsProfileByKind("base")
	cases := []string{"block suffix example.invalid\n", "block exact 192.0.2.1\n", "block exact *.example.invalid\n", "allow exact telemetry.device.invalid\nblock exact telemetry.device.invalid\n", "block exact account.hihonor.com\n", "block exact www.youtube.com\n", "block exact yandex.ru\n", "allow exact googleads.g.doubleclick.net\n", strings.Repeat("block exact telemetry.device.invalid\n", 513), strings.Repeat("# x\n", 16385)}
	for i, v := range cases {
		if e := os.WriteFile(path, []byte(v), 0600); e != nil {
			t.Fatal(e)
		}
		if _, e := adsExtraAt(iot, nil, h); e == nil {
			t.Fatalf("invalid rules accepted case %d", i)
		}
		if _, e := adsExtraAt(b, nil, h); e != nil {
			t.Fatal("inactive invalid IoT file must not affect BASE", e)
		}
	}
	if e := os.WriteFile(path, []byte("block exact telemetry.device.invalid\n"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Chmod(path, 0644); e != nil {
		t.Fatal(e)
	}
	if _, e := adsExtraAt(iot, nil, h); e == nil {
		t.Fatal("non-private rules accepted")
	}
	if e := os.Remove(path); e != nil {
		t.Fatal(e)
	}
	target := filepath.Join(h, "target.rules")
	if e := os.WriteFile(target, []byte("block exact telemetry.device.invalid\n"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(target, path); e != nil {
		t.Fatal(e)
	}
	if _, e := adsExtraAt(iot, nil, h); e == nil {
		t.Fatal("symlink accepted")
	}
	if e := os.Remove(path); e != nil {
		t.Fatal(e)
	}
	if e := os.Mkdir(path, 0700); e != nil {
		t.Fatal(e)
	}
	if _, e := adsExtraAt(iot, nil, h); e == nil {
		t.Fatal("directory accepted")
	}
	if e := os.Remove(path); e != nil {
		t.Fatal(e)
	}
	if e := syscall.Mkfifo(path, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := adsExtraAt(iot, nil, h); e == nil {
		t.Fatal("FIFO accepted")
	}
}

func TestADSIoTWireIsolation(t *testing.T) {
	h := t.TempDir()
	if e := os.WriteFile(filepath.Join(h, "iot.rules"), []byte("block exact telemetry.device.invalid\nallow exact telemetry.base.invalid\n"), 0600); e != nil {
		t.Fatal(e)
	}
	base, _, e := adsParseDomains(strings.NewReader("telemetry.base.invalid\n"), 100, 1)
	if e != nil {
		t.Fatal(e)
	}
	for _, kind := range []string{"base", "iot"} {
		t.Run(kind, func(t *testing.T) {
			p, _ := adsProfileByKind(kind)
			ex, e := adsExtraAt(p, base, h)
			if e != nil {
				t.Fatal(e)
			}
			l, e := net.Listen("tcp4", "127.0.0.1:0")
			if e != nil {
				t.Fatal(e)
			}
			port := l.Addr().(*net.TCPAddr).Port
			l.Close()
			cnt := &adsCounters{}
			up := &privacyFake{name: "iot-test"}
			srv, e := newADSProxy(netip.MustParseAddr("127.0.0.1"), port, adsHealthTier(p), base, ex, cnt, []upstream.Upstream{up})
			if e != nil {
				t.Fatal(e)
			}
			if e = srv.Start(context.Background()); e != nil {
				t.Fatal(e)
			}
			defer srv.Shutdown(context.Background())
			for _, nt := range []string{"udp", "tcp"} {
				for _, q := range []struct {
					name    string
					blocked bool
				}{{"telemetry.device.invalid.", kind == "iot"}, {"telemetry.base.invalid.", kind != "iot"}, {"sub.telemetry.device.invalid.", false}, {"yandex.ru.", false}} {
					r, _, e := (&dns.Client{Net: nt, Timeout: 2 * time.Second}).Exchange(new(dns.Msg).SetQuestion(q.name, dns.TypeA), fmt.Sprintf("127.0.0.1:%d", port))
					if e != nil || r == nil || q.blocked && r.Rcode != dns.RcodeNameError || !q.blocked && (r.Rcode != dns.RcodeSuccess || len(r.Answer) == 0) {
						t.Fatalf("%s %s %s: %v %v", kind, nt, q.name, r, e)
					}
				}
			}
			if cnt.queries.Load() != 8 || cnt.blocked.Load() != 2 || up.calls.Load() != 3 {
				t.Fatalf("unexpected queries/blocked/upstream %d/%d/%d", cnt.queries.Load(), cnt.blocked.Load(), up.calls.Load())
			}
		})
	}
}
