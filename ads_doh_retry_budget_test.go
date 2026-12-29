package main

import (
	"crypto/x509"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/miekg/dns"
)

func TestADSDoHSingleAttempt(t *testing.T) {
	var calls atomic.Int32
	var stall atomic.Bool
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if stall.Load() {
			<-r.Context().Done()
			return
		}
		var data []byte
		if r.Method == "GET" {
			data, _ = base64.RawURLEncoding.DecodeString(r.URL.Query().Get("dns"))
		} else {
			data, _ = io.ReadAll(r.Body)
		}
		q := new(dns.Msg)
		if q.Unpack(data) != nil {
			http.Error(w, "bad", 400)
			return
		}
		b, _ := new(dns.Msg).SetReply(q).Pack()
		w.Header().Set("Content-Type", "application/dns-message")
		w.Write(b)
	}))
	defer s.Close()
	pool := x509.NewCertPool()
	pool.AddCert(s.Certificate())
	opts := &upstream.Options{Timeout: 150 * time.Millisecond, RootCAs: pool, DisableDoHRetry: true}
	if !opts.Clone().DisableDoHRetry {
		t.Fatal("clone dropped retry flag")
	}
	u, e := upstream.AddressToUpstream(s.URL+"/dns-query", opts)
	if e != nil {
		t.Fatal(e)
	}
	defer u.Close()
	q := new(dns.Msg).SetQuestion("warm.example.invalid.", dns.TypeA)
	if _, e = u.Exchange(q); e != nil {
		t.Fatal(e)
	}
	calls.Store(0)
	stall.Store(true)
	start := time.Now()
	if _, e = u.Exchange(new(dns.Msg).SetQuestion("stall.example.invalid.", dns.TypeA)); e == nil {
		t.Fatal("expected timeout")
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("DoH attempts=%d", n)
	}
	t.Logf("single timeout %v", time.Since(start))
	stall.Store(false)
	if _, e = u.Exchange(new(dns.Msg).SetQuestion("recover.example.invalid.", dns.TypeA)); e != nil {
		t.Fatal(e)
	}
}
