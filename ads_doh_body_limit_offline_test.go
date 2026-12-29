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
	"testing"
	"time"
)

func TestADSDoHWireBodyBound(t *testing.T) {
	for _, h2 := range []bool{false, true} {
		t.Run(fmt.Sprintf("h2=%v", h2), func(t *testing.T) {
			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, e := base64.RawURLEncoding.DecodeString(r.URL.Query().Get("dns"))
				q := new(dns.Msg)
				if e != nil || q.Unpack(raw) != nil {
					http.Error(w, "bad query", 400)
					return
				}
				m := new(dns.Msg).SetReply(q)
				rr, e := dns.NewRR(q.Question[0].Name + " 30 IN A 192.0.2.1")
				if e != nil {
					http.Error(w, "bad fixture RR", 500)
					return
				}
				m.Answer = []dns.RR{rr}
				switch q.Question[0].Name {
				case "exact.example.invalid.", "oversize.example.invalid.":
					p := &dns.EDNS0_PADDING{}
					opt := &dns.OPT{Hdr: dns.RR_Header{Name: ".", Rrtype: dns.TypeOPT, Class: 4096}, Option: []dns.EDNS0{p}}
					m.Extra = append(m.Extra, opt)
					raw, e = m.Pack()
					if e != nil {
						http.Error(w, "pack", 500)
						return
					}
					p.Padding = make([]byte, dns.MaxMsgSize-len(raw))
					raw, e = m.Pack()
					if e != nil || len(raw) != dns.MaxMsgSize {
						http.Error(w, "exact limit pack", 500)
						return
					}
					if q.Question[0].Name == "oversize.example.invalid." {
						raw = append(raw, make([]byte, 1024*1024)...)
					}
				default:
					raw, e = m.Pack()
					if e != nil {
						http.Error(w, "pack", 500)
						return
					}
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
			for _, c := range []struct {
				name    string
				wantErr bool
			}{{"normal.example.invalid.", false}, {"exact.example.invalid.", false}, {"oversize.example.invalid.", true}, {"recovered.example.invalid.", false}} {
				r, e := u.Exchange(new(dns.Msg).SetQuestion(c.name, dns.TypeA))
				if (e != nil) != c.wantErr || !c.wantErr && (r == nil || r.Rcode != 0 || len(r.Answer) != 1) {
					t.Errorf("%s expected error=%v got error=%v answer_present=%v", c.name, c.wantErr, e, r != nil)
				} else {
					t.Logf("PASS %s error=%v", c.name, e != nil)
				}
			}
		})
	}
}
