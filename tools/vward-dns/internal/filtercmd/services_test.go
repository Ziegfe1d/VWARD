package filtercmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/miekg/dns"
)

const scopeMap = `{"schema":1,"servers":[{"id":"s1","url":"https://first.example/private1/dns-query","bootstrap":"192.0.2.1"},{"id":"s2","url":"https://second.example/private2/dns-query","bootstrap":"2001:db8::2"}],"bindings":[{"id":"alpha.example","server":"s1","domains":["example-one.test","media-one.test"]},{"id":"beta.example","server":"s2","domains":["example-two.test"]}]}`

func TestServiceMapRealForwarding(t *testing.T) {
	var one, two, defaultCalls atomic.Int32
	var failOne atomic.Bool
	doh := func(c *atomic.Int32, fail *atomic.Bool, prefix string) *httptest.Server {
		return httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c.Add(1)
			if fail != nil && fail.Load() {
				http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
				return
			}
			wire, err := io.ReadAll(r.Body)
			q := new(dns.Msg)
			if err != nil || q.Unpack(wire) != nil || len(q.Question) != 1 {
				http.Error(w, "bad query", 400)
				return
			}
			m := new(dns.Msg).SetReply(q)
			rr, err := dns.NewRR(fmt.Sprintf("%s 60 IN %s %s", q.Question[0].Name, dns.TypeToString[q.Question[0].Qtype], map[uint16]string{dns.TypeA: prefix, dns.TypeAAAA: "2001:db8::2"}[q.Question[0].Qtype]))
			if err != nil {
				http.Error(w, "bad type", 400)
				return
			}
			m.Answer = []dns.RR{rr}
			res, err := m.Pack()
			if err != nil {
				http.Error(w, "bad reply", 500)
				return
			}
			w.Header().Set("Content-Type", dnsMediaType)
			_, _ = w.Write(res)
		}))
	}
	a := doh(&one, &failOne, "192.0.2.10")
	defer a.Close()
	b := doh(&two, nil, "192.0.2.20")
	defer b.Close()
	ordinary := doh(&defaultCalls, nil, "192.0.2.30")
	defer ordinary.Close()
	toUpstream := func(server *httptest.Server) *dohUpstream {
		u, _ := url.Parse(server.URL)
		return &dohUpstream{endpoint: u, client: server.Client()}
	}
	servers := map[string]*httptest.Server{"s1": a, "s2": b}
	// Use the very file produced by the CLI from a saved catalog revision,
	// not a handcrafted active plan. The host fixtures answer real TLS.
	d := t.TempDir()
	if err := os.Chmod(d, 0700); err != nil {
		t.Fatal(err)
	}
	catalog := filepath.Join(d, "doh-catalog.private")
	request := filepath.Join(d, "selection.private")
	prepared := filepath.Join(d, "plan.private")
	cat := "VWARD_DOH_CATALOG_V1\t2\ns1\thttps://first.example/private1/dns-query\ns2\thttps://second.example/private2/dns-query\n"
	if err := os.WriteFile(catalog, []byte(cat), 0600); err != nil {
		t.Fatal(err)
	}
	var doc serviceMapDocument
	if err := json.Unmarshal([]byte(scopeMap), &doc); err != nil {
		t.Fatal(err)
	}
	prepare := planPreparation{Schema: 1, Revision: 2, Bindings: doc.Bindings}
	for _, s := range doc.Servers {
		prepare.Upstreams = append(prepare.Upstreams, preparationUpstream{s.ID, s.Bootstrap})
	}
	raw, err := json.Marshal(prepare)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(request, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err = run([]string{"prepare-service-plan", "-catalog", catalog, "-request", request, "-output", prepared}); err != nil {
		t.Fatal(err)
	}
	input, err := checkedPreparedInput(prepared, catalog)
	if err != nil {
		t.Fatal(err)
	}
	scoped, err := compileServiceMap(bytes.NewReader(input), func(id string, u *url.URL, ip netip.Addr) (upstream.Upstream, error) {
		if id == "s1" && (u.Hostname() != "first.example" || !ip.Is4()) || id == "s2" && (u.Hostname() != "second.example" || !ip.Is6()) {
			t.Fatal("wrong configured DoH endpoint")
		}
		return toUpstream(servers[id]), nil
	})
	if err != nil {
		t.Fatalf("parse service map: %v", err)
	}
	defer scoped.close()
	p, err := parseRules(strings.NewReader("block suffix ads.example-one.test\nblock exact ads.example-two.test\nblock suffix ads.ordinary.test\n"))
	if err != nil {
		t.Fatal(err)
	}
	srv, err := newFilterProxyScoped(0, p, []upstream.Upstream{toUpstream(ordinary)}, scoped)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err = srv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer srv.Shutdown(ctx)
	for _, transport := range []struct {
		name  string
		proto proxy.Proto
	}{{"udp", proxy.ProtoUDP}, {"tcp", proxy.ProtoTCP}} {
		c := &dns.Client{Net: transport.name, Timeout: 2 * time.Second}
		ask := func(name string, typ uint16, rcode int, ip string) {
			r, _, e := c.Exchange(new(dns.Msg).SetQuestion(name, typ), srv.Addr(transport.proto).String())
			if e != nil || r == nil || r.Rcode != rcode {
				t.Fatalf("%s %s %d: %v %v", transport.name, name, typ, r, e)
			}
			if ip != "" && (len(r.Answer) != 1 || !strings.HasSuffix(r.Answer[0].String(), "\t"+ip)) {
				t.Fatalf("wrong upstream for %s: %v", name, r.Answer)
			}
		}
		ask("www.example-one.test.", dns.TypeA, dns.RcodeSuccess, "192.0.2.10")
		ask("media-one.test.", dns.TypeA, dns.RcodeSuccess, "192.0.2.10")
		ask("api.example-two.test.", dns.TypeAAAA, dns.RcodeSuccess, "2001:db8::2")
		ask("notexample-one.test.", dns.TypeA, dns.RcodeSuccess, "192.0.2.30")
		ask("a.ads.example-one.test.", dns.TypeA, dns.RcodeNameError, "")
		ask("ads.example-two.test.", dns.TypeAAAA, dns.RcodeNameError, "")
		ask("ads.ordinary.test.", dns.TypeA, dns.RcodeNameError, "")
		failOne.Store(true)
		ask("cdn.ads.ordinary.test.", dns.TypeAAAA, dns.RcodeNameError, "")
		ask("a.ads.example-one.test.", dns.TypeAAAA, dns.RcodeNameError, "")
		ask("www.example-one.test.", dns.TypeA, dns.RcodeServerFailure, "")
		ask("api.example-two.test.", dns.TypeA, dns.RcodeSuccess, "192.0.2.20")
		ask("ordinary.test.", dns.TypeA, dns.RcodeSuccess, "192.0.2.30")
		failOne.Store(false)
		ask("www.example-one.test.", dns.TypeA, dns.RcodeSuccess, "192.0.2.10")
	}
	if one.Load() != 8 || two.Load() != 4 || defaultCalls.Load() != 4 {
		t.Fatalf("unintended alternate resolver used: %d / %d / %d", one.Load(), two.Load(), defaultCalls.Load())
	}
}

func TestScopedMapConflictsBeforeAnyClient(t *testing.T) {
	for _, raw := range []string{
		strings.Replace(scopeMap, "example-two.test", "sub.example-one.test", 1),
		strings.Replace(scopeMap, `"server":"s2"`, `"server":"s4"`, 1),
		strings.Replace(scopeMap, "https://first.example/", "http://first.example/", 1),
		strings.Replace(scopeMap, "https://first.example/", "https://secret@first.example/", 1),
		strings.Replace(scopeMap, "2001:db8::2", "::1", 1),
		strings.Replace(scopeMap, `"schema":1`, `"schema":1,"schema":1`, 1),
		strings.Replace(scopeMap, `"server":"s2"`, `"server":"s1","server":"s2"`, 1),
		scopeMap + `{"schema":1}`,
	} {
		_, e := compileServiceMap(strings.NewReader(raw), func(string, *url.URL, netip.Addr) (upstream.Upstream, error) {
			t.Fatal("invalid snapshot opened an upstream")
			return nil, nil
		})
		if e == nil {
			t.Fatal("accepted an invalid service map")
		}
		if strings.Contains(e.Error(), "private") || strings.Contains(e.Error(), "secret@") {
			t.Fatal("failure leaked a secret")
		}
	}
}

func TestServicePlanRequiresOwnedPrivateFile(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "doh.service-plan.private")
	if err := os.WriteFile(p, []byte(scopeMap), 0600); err != nil {
		t.Fatal(err)
	}
	f, err := openServiceMap(p)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	q := filepath.Join(d, "alias")
	if err = os.Symlink(p, q); err != nil {
		t.Fatal(err)
	}
	if f, err = openServiceMap(q); err == nil {
		f.Close()
		t.Fatal("accepted a symlink")
	}
	if err = os.Chmod(p, 0644); err != nil {
		t.Fatal(err)
	}
	if f, err = openServiceMap(p); err == nil {
		f.Close()
		t.Fatal("accepted a public address file")
	}
}
