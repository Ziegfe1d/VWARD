package main

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/miekg/dns"
)

type privacyFake struct {
	name  string
	mode  atomic.Int32
	calls atomic.Int32
}

func (f *privacyFake) Address() string { return f.name }
func (*privacyFake) Close() error      { return nil }
func (f *privacyFake) Exchange(q *dns.Msg) (*dns.Msg, error) {
	f.calls.Add(1)
	switch f.mode.Load() {
	case 1:
		return nil, errors.New("simulated transfer failure")
	case 2:
		return new(dns.Msg).SetRcode(q, dns.RcodeServerFailure), nil
	case 3:
		return new(dns.Msg).SetRcode(q, dns.RcodeNameError), nil
	}
	return adsFakeUpstream{}.Exchange(q)
}
func TestADSPrimaryReservePrivacy(t *testing.T) {
	primary, reserve := &privacyFake{name: "primary"}, &privacyFake{name: "reserve"}
	base, _, err := adsParseDomains(strings.NewReader("ads.example.net\n"), 10, 1)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	addr := listener.Addr().String()
	listener.Close()
	p, err := newADSProxy(netip.MustParseAddr("127.0.0.1"), port, "test", base, nil, &adsCounters{}, []upstream.Upstream{primary, reserve})
	if err != nil {
		t.Fatal(err)
	}
	if err = p.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer p.Shutdown(context.Background())
	for _, tc := range []struct {
		name              string
		mode, reserveMode int32
		rcode             int
		pc, rc            int32
	}{
		{"healthy.example.net.", 0, 0, dns.RcodeSuccess, 1, 0},
		{"negative.example.net.", 3, 0, dns.RcodeNameError, 2, 0},
		{"ads.example.net.", 0, 0, dns.RcodeNameError, 2, 0},
		{"transfer.example.net.", 1, 0, dns.RcodeSuccess, 3, 1},
		{"servfail.example.net.", 2, 0, dns.RcodeSuccess, 4, 2},
		{"bothfail.example.net.", 1, 1, dns.RcodeServerFailure, 5, 3},
		{"recovered.example.net.", 0, 0, dns.RcodeSuccess, 6, 3},
	} {
		primary.mode.Store(tc.mode)
		reserve.mode.Store(tc.reserveMode)
		r, _, err := (&dns.Client{Timeout: 2 * time.Second}).Exchange(new(dns.Msg).SetQuestion(tc.name, dns.TypeA), addr)
		if err != nil || r == nil || r.Rcode != tc.rcode || primary.calls.Load() != tc.pc || reserve.calls.Load() != tc.rc {
			t.Fatalf("%s: response=%v err=%v primary=%d reserve=%d", tc.name, r, err, primary.calls.Load(), reserve.calls.Load())
		}
	}
}
func TestADSAliasMode(t *testing.T) {
	base, _, err := adsParseDomains(strings.NewReader("tracker.example.net\n"), 10, 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		qtype  uint16
		record string
		want   bool
	}{
		{dns.TypeHTTPS, "alias.example.net. 60 IN HTTPS 0 tracker.example.net.", true},
		{dns.TypeSVCB, "alias.example.net. 60 IN SVCB 0 tracker.example.net.", true},
		{dns.TypeHTTPS, "alias.example.net. 60 IN HTTPS 1 tracker.example.net.", false},
		{dns.TypeHTTPS, "unrelated.example.net. 60 IN HTTPS 0 tracker.example.net.", false},
		{dns.TypeHTTPS, "alias.example.net. 60 IN HTTPS 0 .", false},
	} {
		r := new(dns.Msg).SetReply(new(dns.Msg).SetQuestion("alias.example.net.", tc.qtype))
		rr, e := dns.NewRR(tc.record)
		if e != nil {
			t.Fatal(e)
		}
		r.Answer = []dns.RR{rr}
		if got := adsBlocked(base, nil, "alias.example.net.", r); got != tc.want {
			t.Errorf("%s want %t got %t", tc.record, tc.want, got)
		}
	}
}

func TestADSProtectedTelemetryNarrow(t *testing.T) {
	base, _, err := adsParseDomains(strings.NewReader("clientmetrics-pa.googleapis.com\nplay-services-telemetry.googleapis.com\nplay.google.com\nwww.googleapis.com\n"), 10, 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range []string{"clientmetrics-pa.googleapis.com", "play-services-telemetry.googleapis.com"} {
		if !adsBlocked(base, nil, x, nil) {
			t.Errorf("known telemetry passed: %s", x)
		}
	}
	for _, x := range []string{"www.googleapis.com", "play.google.com", "notclientmetrics-pa.googleapis.com", "other.googleapis.com"} {
		if adsBlocked(base, nil, x, nil) {
			t.Errorf("essential/unverified blocked: %s", x)
		}
	}
}

func TestADSProPinnedFixture(t *testing.T) {
	path := "../vward-ads-fixture/pro.txt"
	if _, e := os.Stat(path); os.IsNotExist(e) {
		t.Skip("pinned Pro fixture unavailable")
	}
	p, n, e := adsLoadPinned(path, adsBase)
	if e != nil {
		t.Fatal(e)
	}
	if n != 241597 {
		t.Fatalf("pro count=%d", n)
	}
	d, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	damaged := filepath.Join(t.TempDir(), "pro.txt")
	if e = os.WriteFile(damaged, append(d, []byte("\n# altered\n")...), 0600); e != nil {
		t.Fatal(e)
	}
	if _, _, e = adsLoadPinned(damaged, adsBase); e == nil {
		t.Fatal("modified cached Pro accepted")
	}
	for _, x := range []string{"googleads.g.doubleclick.net", "clientmetrics-pa.googleapis.com", "play-services-telemetry.googleapis.com"} {
		if !adsBlocked(p, nil, x, nil) {
			t.Errorf("pro did not block %s", x)
		}
	}
	for _, x := range []string{"www.youtube.com", "yandex.ru", "play.google.com", "account.hihonor.com"} {
		if adsBlocked(p, nil, x, nil) {
			t.Errorf("pro blocked %s", x)
		}
	}
}

func TestADSLocalExactRules(t *testing.T) {
	f := filepath.Join(t.TempDir(), "custom.rules")
	base, _, err := adsParseDomains(strings.NewReader("ads.example.net\n"), 10, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(f, []byte("allow exact ads.example.net\nblock exact unwanted.example.net\n"), 0600); err != nil {
		t.Fatal(err)
	}
	local, err := adsLoadCustom(f)
	if err != nil {
		t.Fatal(err)
	}
	if adsBlockedWithCustom(base, nil, local, "ads.example.net", nil) || !adsBlockedWithCustom(base, nil, local, "unwanted.example.net", nil) || adsBlockedWithCustom(base, nil, local, "sub.unwanted.example.net", nil) {
		t.Fatal("unexpected local rule")
	}
	for _, bad := range []string{"block suffix example.net\n", "allow exact ads.example.net\nblock exact ads.example.net\n", strings.Repeat("x", 65537)} {
		if err = os.WriteFile(f, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err = adsLoadCustom(f); err == nil {
			t.Fatalf("bad local file accepted: %.60s", bad)
		}
	}
}
