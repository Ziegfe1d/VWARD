package main

import (
	"context"
	"encoding/json"
	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/dnsfilter"
	"github.com/miekg/dns"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReportFixtureCmd(t *testing.T) {
	if os.Getenv("VWARD_REPORT_FIXTURE_CMD") != "1" {
		return
	}
	for i, s := range os.Args {
		if s == "--" {
			if e := run(os.Args[i+1:]); e != nil {
				os.Exit(8)
			}
			os.Exit(0)
		}
	}
	os.Exit(9)
}
func TestProductCGIObservation(t *testing.T) {
	if _, e := exec.LookPath("jq"); e != nil {
		t.Skip("CGI requires jq")
	}
	dir := t.TempDir()
	_ = os.Chmod(dir, 0700)
	nonce, _ := newReceiptToken()
	rules, _ := dnsfilter.Parse(strings.NewReader("block exact ads.example.test\n"))
	p, e := newProxyWithPolicySource(netip.MustParseAddr("127.0.0.2"), 0, []upstream.Upstream{&productAdUpstream{}}, []string{"example.test"}, "", func() *dnsfilter.Policy { return rules }, nil, nonce)
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	if e = p.Start(ctx); e != nil {
		t.Fatal(e)
	}
	defer p.Shutdown(ctx)
	ep := p.Addr(proxy.ProtoUDP).String()
	owner, e := publishReceipt(dir, ep, nonce)
	if e != nil {
		t.Fatal(e)
	}
	defer owner()
	for _, q := range []string{"ads.example.test.", "ads.example.test.", "other.example.test."} {
		if _, _, e = (&dns.Client{Timeout: time.Second}).Exchange(new(dns.Msg).SetQuestion(q, dns.TypeA), ep); e != nil {
			t.Fatal(e)
		}
	}
	exe, _ := os.Executable()
	wrapper := filepath.Join(dir, "fixture")
	if e = os.WriteFile(wrapper, []byte("#!/bin/sh\nexec \"$VWARD_REPORT_TEST_BINARY\" -test.run=^TestReportFixtureCmd$ -- \"$@\"\n"), 0700); e != nil {
		t.Fatal(e)
	}
	root, e := filepath.Abs("../..")
	if e != nil {
		t.Fatal(e)
	}
	call := func(view string) (metricsReport, bool) {
		cmd := exec.Command("sh", filepath.Join(root, "web/cgi-bin/api.cgi"))
		cmd.Env = append(os.Environ(), "VWARD_REPORT_FIXTURE_CMD=1", "VWARD_REPORT_TEST_BINARY="+exe, "VWARD_FILTER_STATS_DIR="+dir, "VWARD_DNS_BIN="+wrapper, "QUERY_STRING=action=ads-data"+view, "HTTP_X_VWARD_REQUEST=console", "REQUEST_METHOD=GET", "VWARD_CONSOLE_AUTH_CONF="+filepath.Join(dir, "auth"), "VWARD_CONSOLE_CACHE_DIR="+filepath.Join(dir, "cache"), "VWARD_COMPONENT_STATE="+filepath.Join(dir, "components"), "VWARD_RCI_BASE=http://127.0.0.1:1", "JQ=/usr/bin/jq")
		out, e := cmd.Output()
		if e != nil {
			t.Fatal(e)
		}
		_, raw, ok := strings.Cut(string(out), "\n\n")
		if !ok {
			t.Fatal("no CGI body")
		}
		var v struct {
			FilterMetrics *metricsReport `json:"filter_metrics"`
		}
		if e = json.Unmarshal([]byte(raw), &v); e != nil {
			t.Fatal(e)
		}
		if v.FilterMetrics == nil {
			return metricsReport{}, false
		}
		return *v.FilterMetrics, true
	}
	for _, view := range []string{"&view=filter-metrics", ""} {
		m, ok := call(view)
		if !ok || m.Total != 3 || m.Blocked != 2 || m.UnknownTotal != 3 || m.Scope != "scoped_listener" {
			t.Fatal(view, m, ok)
		}
	}
	badResult := "{\"scope\":\"scoped_listener\",\"identity\":\"unverified\",\"enabled\":true,\"total\":1,\"blocked\":1,\"unknown_total\":1,\"unknown_blocked\":1}"
	if e = os.WriteFile(wrapper, []byte("#!/bin/sh\nprintf '%s\\n' '"+badResult+"'\nexit 1\n"), 0700); e != nil {
		t.Fatal(e)
	}
	if _, ok := call("&view=filter-metrics"); ok {
		t.Fatal("failed process became successful metrics")
	}

	owner()
	if _, ok := call("&view=filter-metrics"); ok {
		t.Fatal("missing snapshot became zero")
	}

}
