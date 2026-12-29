package main

import (
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/miekg/dns"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestADSDoHNoRedirectWhenSingleAttempt(t *testing.T) {
	for _, h2 := range []bool{false, true} {
		t.Run(fmt.Sprintf("h2=%v", h2), func(t *testing.T) {
			var first, redirect atomic.Int32
			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, e := base64.RawURLEncoding.DecodeString(r.URL.Query().Get("dns"))
				q := new(dns.Msg)
				if e != nil || q.Unpack(raw) != nil || len(q.Question) != 1 {
					http.Error(w, "bad", 400)
					return
				}
				if r.URL.Path == "/redirect" {
					redirect.Add(1)
				} else {
					first.Add(1)
					if q.Question[0].Name == "redirect.example.invalid." {
						http.Redirect(w, r, "/redirect?"+r.URL.RawQuery, http.StatusTemporaryRedirect)
						return
					}
				}
				m := new(dns.Msg).SetReply(q)
				rr, _ := dns.NewRR(q.Question[0].Name + " 30 IN A 192.0.2.1")
				m.Answer = []dns.RR{rr}
				raw, e = m.Pack()
				if e != nil {
					http.Error(w, "pack", 500)
					return
				}
				w.Header().Set("Content-Type", "application/dns-message")
				_, _ = w.Write(raw)
			}))
			srv.EnableHTTP2 = h2
			srv.StartTLS()
			defer srv.Close()
			pool := x509.NewCertPool()
			pool.AddCert(srv.Certificate())
			u, e := upstream.AddressToUpstream(srv.URL+"/dns-query", &upstream.Options{Timeout: 2500 * time.Millisecond, DisableDoHRetry: true, RootCAs: pool, Logger: slog.New(slog.DiscardHandler)})
			if e != nil {
				t.Fatal(e)
			}
			defer u.Close()
			r, e := u.Exchange(new(dns.Msg).SetQuestion("redirect.example.invalid.", dns.TypeA))
			if e == nil || r != nil || first.Load() != 1 || redirect.Load() != 0 {
				t.Errorf("expected one rejected 307 and no redirected request, got error=%v response=%v first=%d redirect=%d", e, r, first.Load(), redirect.Load())
			} else {
				t.Logf("PASS rejected redirect first=%d redirect=%d", first.Load(), redirect.Load())
			}
			r, e = u.Exchange(new(dns.Msg).SetQuestion("normal.example.invalid.", dns.TypeA))
			if e != nil || r == nil || r.Rcode != 0 || len(r.Answer) != 1 || first.Load() != 2 {
				t.Fatalf("normal recovery failed r=%v err=%v first=%d", r, e, first.Load())
			}
			t.Logf("PASS normal recovery")
		})
	}
}
