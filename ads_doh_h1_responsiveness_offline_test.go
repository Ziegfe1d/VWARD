package main

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/miekg/dns"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// A pair of deliberately stalled requests must not monopolize all active
// connections available to the otherwise responsive resolver.
func TestADSDoHStalledPairResponsiveness(t *testing.T) {
	for _, h2 := range []bool{false, true} {
		t.Run(fmt.Sprintf("h2=%v", h2), func(t *testing.T) {
			entered := make(chan struct{}, 2)
			release := make(chan struct{})
			var once sync.Once
			stop := func() { once.Do(func() { close(release) }) }
			defer stop()
			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, e := base64.RawURLEncoding.DecodeString(r.URL.Query().Get("dns"))
				q := new(dns.Msg)
				if e != nil || q.Unpack(raw) != nil || len(q.Question) != 1 {
					http.Error(w, "bad", 400)
					return
				}
				if strings.HasPrefix(q.Question[0].Name, "stall-") {
					entered <- struct{}{}
					select {
					case <-release:
					case <-r.Context().Done():
						return
					case <-time.After(5 * time.Second):
						return
					}
				}
				m := new(dns.Msg).SetReply(q)
				rr, _ := dns.NewRR(q.Question[0].Name + " 30 IN A 192.0.2.1")
				m.Answer = []dns.RR{rr}
				raw, e = m.Pack()
				if e != nil {
					http.Error(w, "bad pack", 500)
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
			ch := make(chan error, 2)
			for i := range 2 {
				go func() {
					_, e := u.Exchange(new(dns.Msg).SetQuestion(fmt.Sprintf("stall-%d.example.invalid.", i), dns.TypeA))
					ch <- e
				}()
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			for range 2 {
				select {
				case <-entered:
				case <-ctx.Done():
					stop()
					t.Fatal("stalled requests failed to establish before test")
				}
			}
			start := time.Now()
			r, e := u.Exchange(new(dns.Msg).SetQuestion("healthy.example.invalid.", dns.TypeA))
			elapsed := time.Since(start)
			stop()
			for range 2 {
				<-ch
			}
			if e != nil || r == nil || r.Rcode != 0 || len(r.Answer) != 1 || elapsed > time.Second {
				t.Fatalf("healthy request delayed/fails behind stalled pair: elapsed=%v err=%v response=%v", elapsed, e, r)
			}
			t.Logf("PASS healthy elapsed=%v", elapsed)
		})
	}
}
