package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filterpack"
	"github.com/miekg/dns"
)

func TestStockFrontColdRequestedGenerationUnavailable(t *testing.T) {
	dir := stageDir(t)
	g := stageGen(t, dir, "none", "ads.other.test\n")
	v, e := filterpack.SetIntent(dir, "none", "on", g, stageBudget)
	if e != nil {
		t.Fatal(e)
	}
	// A different staged snapshot does not inherit approval. Simulates reboot between
	// staging and confirmation without inventing malformed fixture bytes.
	next := stageGen(t, dir, g, "different.test\n")
	if e = os.Remove(filepath.Join(dir, "gen-"+g)); e != nil {
		t.Fatal(e)
	} // approved image no longer recoverable

	f := newStockFrontFilter(dir)
	a, b := &productAdUpstream{}, &productAdUpstream{}
	custom := func(u upstream.Upstream) *proxy.CustomUpstreamConfig {
		return proxy.NewCustomUpstreamConfig(&proxy.UpstreamConfig{Upstreams: []upstream.Upstream{u}}, false, 0, false)
	}
	live := &frontLive{}
	live.swap(&frontDispatch{native: nativeFrontObservation{Zones: []string{"vpn.test"}}, selection: "none", ordinary: custom(a), vpn: custom(b), expires: time.Now().Add(time.Minute)})
	token, e := newReceiptToken()
	if e != nil {
		t.Fatal(e)
	}
	p, e := newFrontProxy(0, live, f, token)
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	if e = p.Start(ctx); e != nil {
		t.Fatal(e)
	}
	defer p.Shutdown(ctx)
	md := metricsTestDir(t)
	release, e := publishReceipt(md, p.Addr(proxy.ProtoUDP).String(), token)
	if e != nil {
		t.Fatal(e)
	}
	defer release()

	ask := func(want int, names ...string) {
		t.Helper()
		for _, name := range names {
			for _, proto := range []proxy.Proto{proxy.ProtoTCP, proxy.ProtoUDP} {
				r, _, err := (&dns.Client{Net: string(proto), Timeout: time.Second}).Exchange(new(dns.Msg).SetQuestion(name, dns.TypeA), p.Addr(proto).String())
				if err != nil || r == nil || r.Rcode != want {
					t.Fatalf("%s/%s want=%d got=%v err=%v", name, proto, want, r, err)
				}
			}
		}
	}
	ask(dns.RcodeServerFailure, "ads.other.test.", "different.test.", "a.vpn.test.")
	checkReport := func(enabled bool, gen string) {
		t.Helper()
		m, err := readReport(md)
		if err != nil || m.Enabled != enabled || m.Generation != gen || m.Identity != "unverified" {
			t.Fatal(m, err)
		}

	}
	checkReport(false, "hold")
	// Real CGI -> command -> private receipt -> local DNS front, including the
	// distinction between a required but unavailable policy and operator off.
	if _, ee := exec.LookPath("jq"); ee == nil {
		wrapper := filepath.Join(md, "fixture")
		if ee = os.WriteFile(wrapper, []byte("#!/bin/sh\nexec \"$VWARD_REPORT_TEST_BINARY\" -test.run=^TestReportFixtureCmd$ -- \"$@\"\n"), 0700); ee != nil {
			t.Fatal(ee)
		}
		exe, ee := os.Executable()
		if ee != nil {
			t.Fatal(ee)
		}
		cmd := exec.Command("sh", "../../web/cgi-bin/api.cgi")
		cmd.Env = append(os.Environ(), "VWARD_REPORT_FIXTURE_CMD=1", "VWARD_REPORT_TEST_BINARY="+exe, "VWARD_FILTER_STATS_DIR="+md, "VWARD_DNS_BIN="+wrapper, "QUERY_STRING=action=ads-data&view=filter-metrics", "HTTP_X_VWARD_REQUEST=console", "REQUEST_METHOD=GET", "VWARD_CONSOLE_AUTH_CONF="+filepath.Join(md, "auth"), "VWARD_CONSOLE_CACHE_DIR="+filepath.Join(md, "cache"), "VWARD_COMPONENT_STATE="+filepath.Join(md, "components"), "VWARD_RCI_BASE=http://127.0.0.1:1", "JQ=/usr/bin/jq")
		out, ee := cmd.Output()
		if ee != nil {
			t.Fatal(ee)
		}
		_, raw, ok := strings.Cut(string(out), "\n\n")
		var result struct {
			Metrics struct {
				Generation, Coverage, Identity string
				Enabled                        bool
			} `json:"filter_metrics"`
		}
		if !ok || json.Unmarshal([]byte(raw), &result) != nil || result.Metrics.Generation != "hold" || result.Metrics.Coverage != "listener_only" || result.Metrics.Identity != "unverified" || result.Metrics.Enabled {
			t.Fatal("unconfirmed CGI observation", raw)
		}
	}

	if f.stockReason() != "filter_required_generation_unavailable" || a.calls.Load()+b.calls.Load() != 0 {
		t.Fatal(f.stockReason(), a.calls.Load(), b.calls.Load())
	}
	intent := filepath.Join(dir, "SCOPED-INTENT")
	raw, e := os.ReadFile(intent)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.Remove(intent); e != nil {
		t.Fatal(e)
	}
	if e = f.refresh(); e == nil {
		t.Fatal("missing intent is not explicit off")
	}
	ask(dns.RcodeServerFailure, "ads.other.test.")
	checkReport(false, "hold")
	if e = os.WriteFile(intent, raw, 0600); e != nil {
		t.Fatal(e)
	}
	v, e = filterpack.SetIntent(dir, v.Revision, "on", next, stageBudget)
	if e != nil {
		t.Fatal(e)
	}
	if e = f.refresh(); e != nil {
		t.Fatal(e)
	}
	ask(dns.RcodeNameError, "different.test.")
	ask(dns.RcodeSuccess, "ads.other.test.", "a.vpn.test.")
	checkReport(true, next)
	// Losing the file after successful admission preserves the last verified in-memory policy.
	if e = os.Rename(intent, intent+".saved"); e != nil {
		t.Fatal(e)
	}
	if e = f.refresh(); e == nil {
		t.Fatal("absent is not off")
	}
	ask(dns.RcodeNameError, "different.test.")
	checkReport(true, next)
	if e = os.Rename(intent+".saved", intent); e != nil {
		t.Fatal(e)
	}
	_, e = filterpack.SetIntent(dir, v.Revision, "off", "none", filterpack.Budget{})
	if e != nil {
		t.Fatal(e)
	}
	if e = f.refresh(); e != nil {
		t.Fatal(e)
	}
	ask(dns.RcodeSuccess, "different.test.", "a.vpn.test.")
	checkReport(false, "off")
}

func TestStockHoldReceiptRejectsForgedActiveOrDirect(t *testing.T) {
	for _, s := range []string{"direct=1 generation=hold enabled=0", "direct=0 generation=hold enabled=1"} {
		if _, e := parseScopedOrGlobalStats([]string{"v3 " + strings.TrimSpace(s) + " total=0 blocked=0 unknown_total=0 unknown_blocked=0"}); e == nil {
			t.Fatal(s)
		}
	}
}

func TestStockRestartsWithExactRetainedApprovalOnly(t *testing.T) {
	d := stageDir(t)
	a := stageGen(t, d, "none", "old.test\n")
	v, e := filterpack.SetIntent(d, "none", "on", a, stageBudget)
	if e != nil {
		t.Fatal(e)
	}
	b := stageGen(t, d, a, "new.test\n")
	f := newStockFrontFilter(d)
	got := f.snapshot()
	if got.generation != a || got.rules == nil || !got.rules.BlocksQuery("old.test.") || got.rules.BlocksQuery("new.test.") {
		t.Fatal("did not resume the exact confirmed pack", got.generation)
	}
	// Once previous no longer names that digest, even an orphan gen file must not be used.
	stageGen(t, d, b, "other.test\n")
	if got := newStockFrontFilter(d).snapshot(); got.rules != nil || got.generation != "hold" {
		t.Fatal("used unapproved generation", v.Requested, got.generation)
	}
}

// These are separate private VWARD directories. No firmware/DHCP path is writable here.
func TestStockColdMissingConsentStoreAfterEnrollment(t *testing.T) {
	d, guard := stageDir(t), stageDir(t)
	a := stageGen(t, d, "none", "ads.test\n")
	v, e := filterpack.SetIntent(d, "none", "on", a, stageBudget)
	if e != nil {
		t.Fatal(e)
	}
	f := newStockFrontFilterAt(d, guard)
	if got := f.snapshot(); got.rules == nil || got.generation != a {
		t.Fatal("not admitted", got.generation)
	}
	if e = os.Rename(d, d+".missing"); e != nil {
		t.Fatal(e)
	}
	if got := newStockFrontFilterAt(d, guard).snapshot(); got.rules != nil || got.generation != "hold" {
		t.Fatal("cold store loss must not silently disable", got.generation)
	}
	if e = os.Rename(d+".missing", d); e != nil {
		t.Fatal(e)
	}
	if _, e = filterpack.SetIntent(d, v.Revision, "off", "none", filterpack.Budget{}); e != nil {
		t.Fatal(e)
	}
	if e = f.refresh(); e != nil {
		t.Fatal(e)
	}
	if e = os.Rename(d, d+".missing"); e != nil {
		t.Fatal(e)
	}
	if got := newStockFrontFilterAt(d, guard).snapshot(); got.rules != nil || got.generation != "off" {
		t.Fatal("explicitly disabled should remain disabled")
	}
}
