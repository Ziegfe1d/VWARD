package main

import (
	"context"
	"fmt"
	"github.com/miekg/dns"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

// A and AAAA, each explicit transport; actual socket counter verifies no
// retry, probe, wrong name, wrong type, non-IN class or extra question.
func TestIndependentSingleScopeWireMatrix(t *testing.T) {
	for _, qtype := range []uint16{dns.TypeA, dns.TypeAAAA} {
		for _, proto := range []string{"tcp", "udp"} {
			for _, truncated := range []bool{false, true} {
				if truncated && proto != "udp" {
					continue
				}
				t.Run(fmt.Sprintf("%s_%s_truncated_%t", dns.TypeToString[qtype], proto, truncated), func(t *testing.T) {
					var wires, dials, gates atomic.Int32
					ep, close := stockLabStart(t, "127.0.0.1", dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
						wires.Add(1)
						r := new(dns.Msg).SetReply(q)
						r.Truncated = truncated
						if !truncated {
							if qtype == dns.TypeA {
								r.Answer = []dns.RR{&dns.A{Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: qtype, Class: dns.ClassINET, Ttl: 60}, A: net.ParseIP("93.184.216.34").To4()}}
							} else {
								r.Answer = []dns.RR{&dns.AAAA{Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: qtype, Class: dns.ClassINET, Ttl: 60}, AAAA: net.ParseIP("2606:4700::1111")}}
							}
						}
						_ = w.WriteMsg(r)
					}))
					defer close()
					ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
					defer cancel()
					a := stockPreviewArgs{name: "example.com.", transport: proto, qtype: qtype}
					dial := func(c context.Context, n, target string) (net.Conn, error) {
						dials.Add(1)
						if n != proto+"4" || target != "192.0.2.1:53" {
							t.Errorf("unexpected dial %s %s", n, target)
						}
						return (&net.Dialer{}).DialContext(c, n, ep)
					}
					u := &scopePreviewUpstream{ctx: ctx, base: newTunnelUpstream("192.0.2.1:53", dial), args: a, admit: func() bool { gates.Add(1); return true }}
					good := new(dns.Msg).SetQuestion(a.name, a.qtype)
					wrongName := new(dns.Msg).SetQuestion("other.example.", qtype)
					wrongType := new(dns.Msg).SetQuestion(a.name, dns.TypeTXT)
					wrongClass := good.Copy()
					wrongClass.Question[0].Qclass = dns.ClassCHAOS
					multi := good.Copy()
					multi.Question = append(multi.Question, wrongName.Question...)
					wrongOp := good.Copy()
					wrongOp.Opcode = dns.OpcodeStatus
					for _, bad := range []*dns.Msg{nil, wrongName, wrongType, wrongClass, multi, wrongOp} {
						if _, e := u.Exchange(bad); e == nil {
							t.Fatal("wrong request admitted", bad)
						}
					}
					if dials.Load() != 0 || gates.Load() != 0 || wires.Load() != 0 {
						t.Fatal("unexpected wire before explicit scope", dials.Load(), gates.Load(), wires.Load())
					}
					r, e := u.Exchange(good)
					if e != nil || r == nil || r.Truncated != truncated {
						t.Fatalf("reply %v %v", r, e)
					}
					if !truncated {
						set, ok := scopePublicAddressSet(r, a.name, qtype)
						if !ok || len(set) != 1 {
							t.Fatal("public answer refused", set, ok)
						}
					} else if _, ok := scopePublicAddressSet(r, a.name, qtype); ok {
						t.Fatal("truncated reply falsely complete")
					}
					if _, e = u.Exchange(good); e == nil {
						t.Fatal("duplicate accepted")
					}
					if dials.Load() != 1 || gates.Load() != 1 || wires.Load() != 1 {
						t.Fatal("single wire violated", dials.Load(), gates.Load(), wires.Load())
					}
				})
			}
		}
	}
}
