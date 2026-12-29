package main

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/miekg/dns"
)

func TestAuditDoHRetireKeepsActiveSuccess(t *testing.T) {
	for _, h2 := range []bool{false, true} {
		t.Run(fmt.Sprintf("h2=%t", h2), func(t *testing.T) {
			entered := make(chan struct{}, 1)
			released := make(chan struct{}, 1)
			s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, e := base64.RawURLEncoding.DecodeString(r.URL.Query().Get("dns"))
				q := new(dns.Msg)
				if e != nil || q.Unpack(raw) != nil || len(q.Question) != 1 {
					http.Error(w, "bad", 400)
					return
				}
				if (r.ProtoMajor == 2) != h2 {
					http.Error(w, "wrong-proto", 400)
					return
				}
				name := q.Question[0].Name
				if strings.HasPrefix(name, "slow-") {
					entered <- struct{}{}
					select {
					case <-released:
					case <-r.Context().Done():
						return
					case <-time.After(1500 * time.Millisecond):
						http.Error(w, "release missing", 500)
						return
					}
				}
				if strings.HasPrefix(name, "fail-") {
					http.Error(w, "deliberate", 503)
					return
				}
				m := new(dns.Msg).SetReply(q)
				rr, _ := dns.NewRR(name + " 30 IN A 192.0.2.1")
				m.Answer = []dns.RR{rr}
				b, _ := m.Pack()
				w.Header().Set("Content-Type", "application/dns-message")
				w.Write(b)
			}))
			s.EnableHTTP2 = h2
			s.StartTLS()
			defer s.Close()
			pool := x509.NewCertPool()
			pool.AddCert(s.Certificate())
			u, e := upstream.AddressToUpstream(s.URL+"/dns-query", &upstream.Options{Timeout: 2 * time.Second, RootCAs: pool, Logger: slog.New(slog.DiscardHandler)})
			if e != nil {
				t.Fatal(e)
			}
			defer u.Close()
			for i := 0; i < 20; i++ {
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				ch := make(chan error, 1)
				go func() {
					q := new(dns.Msg).SetQuestion(fmt.Sprintf("slow-%d.invalid.", i), dns.TypeA)
					r, e := u.Exchange(q)
					if e == nil && (r == nil || r.Rcode != dns.RcodeSuccess || len(r.Answer) != 1) {
						e = fmt.Errorf("wrong successful reply %v", r)
					}
					ch <- e
				}()
				select {
				case <-entered:
				case <-ctx.Done():
					cancel()
					t.Fatal("slow active request missing")
				}
				fq := new(dns.Msg).SetQuestion(fmt.Sprintf("fail-%d.invalid.", i), dns.TypeA)
				if _, e = u.Exchange(fq); e == nil {
					cancel()
					t.Fatal("deliberate HTTP503 unexpectedly succeeded")
				}
				released <- struct{}{}
				select {
				case e := <-ch:
					if e != nil {
						cancel()
						t.Fatal("active success lost after concurrent reset", e)
					}
				case <-ctx.Done():
					cancel()
					t.Fatal("active request not completed")
				}
				q := new(dns.Msg).SetQuestion(fmt.Sprintf("normal-%d.invalid.", i), dns.TypeA)
				if r, e := u.Exchange(q); e != nil || r == nil || r.Rcode != dns.RcodeSuccess || len(r.Answer) != 1 {
					cancel()
					t.Fatal("recovery failed", r, e)
				}
				cancel()
			}
		})
	}
}
