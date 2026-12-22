package filtercmd

import (
	"crypto/tls"
	"errors"
	"github.com/miekg/dns"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDoHEndpoint(t *testing.T) {
	for _, raw := range []string{"http://dns.test/dns-query", "https://dns.test/dns-query?token=x", "https://a@dns.test/dns-query", "https://dns.test:444/dns-query", "https://dns.test/dns-query#frag", "https://dns.test/else", "https://127.0.0.1/dns-query"} {
		if _, _, err := parseDoHEndpoint(raw, "192.0.2.1"); err == nil {
			t.Errorf("accepted unsupported URL %q", raw)
		}
	}
	for _, ip := range []string{"", "dns.test", "127.0.0.1", "::1", "169.254.1.1", "0.0.0.0"} {
		if _, _, err := parseDoHEndpoint("https://dns.test/dns-query", ip); err == nil {
			t.Errorf("accepted %q", ip)
		}
	}
	endpoint, ip, err := parseDoHEndpoint("https://DNS.test:443/dns-query", "192.0.2.1")
	if err != nil {
		t.Fatal(err)
	}
	client := newDoHClient(endpoint, ip, &tls.Config{MinVersion: tls.VersionTLS12})
	transport := client.Transport.(*http.Transport)
	if transport.TLSClientConfig.ServerName != "dns.test" || transport.TLSClientConfig.InsecureSkipVerify ||
		transport.Proxy != nil || !errors.Is(client.CheckRedirect(nil, nil), http.ErrUseLastResponse) {
		t.Fatal("DoH connection policy lost")
	}
}

func TestDoHExchange(t *testing.T) {
	endpoint, ip, err := parseDoHEndpoint("https://dns.test/dns-query", "192.0.2.1")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []string{"ok", "different-question", "different-id", "redirect", "oversize"} {
		t.Run(tc, func(t *testing.T) {
			client := newDoHClient(endpoint, ip, &tls.Config{MinVersion: tls.VersionTLS12})
			calls := 0
			client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Method != http.MethodPost || r.URL.String() != endpoint.String() || r.Header.Get("Content-Type") != dnsMediaType {
					t.Fatalf("invalid request %v", r)
				}
				wire, e := io.ReadAll(r.Body)
				if e != nil {
					t.Fatal(e)
				}
				q := new(dns.Msg)
				if e = q.Unpack(wire); e != nil || q.Id != 0 {
					t.Fatalf("invalid query: %v %v", q, e)
				}
				reply := new(dns.Msg).SetReply(q)
				status := http.StatusOK
				switch tc {
				case "different-question":
					reply.Question[0].Name = "other.test."
				case "different-id":
					reply.Id = 1
				case "redirect":
					status = http.StatusTemporaryRedirect
				}
				wire, e = reply.Pack()
				if e != nil {
					t.Fatal(e)
				}
				if tc == "oversize" {
					wire = make([]byte, maxDNSWire+1)
				}
				return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {dnsMediaType}, "Location": {"https://else.test/dns-query"}}, Body: io.NopCloser(strings.NewReader(string(wire)))}, nil
			})
			u := &dohUpstream{endpoint: endpoint, client: client}
			q := new(dns.Msg).SetQuestion("allowed.test.", dns.TypeA)
			q.Id = 123
			res, e := u.Exchange(q)
			if tc == "ok" {
				if e != nil || res == nil || res.Id != 123 {
					t.Fatalf("reply %v, error %v", res, e)
				}
			} else if e == nil {
				t.Fatal("invalid answer accepted")
			}
			if calls != 1 {
				t.Fatalf("made %d requests", calls)
			}
		})
	}
}

func TestNoLoopOrImplicitUpstream(t *testing.T) {
	for _, raw := range []string{"", "127.0.0.1:53", "127.0.0.1:65160", "1.1.1.1:53", "https://dns.test/dns-query"} {
		if _, err := upstreamFor(raw, "", 65160); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
	for _, tc := range [][2]string{{"127.0.0.1:65161", ""}, {"https://dns.test/dns-query", "192.0.2.1"}} {
		u, err := upstreamFor(tc[0], tc[1], 65160)
		if err != nil {
			t.Fatal(err)
		}
		_ = u.Close()
	}
}
