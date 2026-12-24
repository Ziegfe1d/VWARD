package main

// Isolated acceptance MODEL. These sockets simulate an alternate DNS ingress
// and native Keenetic observer. No production admission/writer is introduced.
import (
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/miekg/dns"
)

type cutoverLabRow struct {
	address netip.Addr
	expiry  time.Time
	exit    string
}
type cutoverLabEvidence struct {
	answers          []cutoverLabRow
	native           map[netip.Addr]cutoverLabRow
	needV6           bool
	nativeV6Observed bool
}

// This gate is test-only. A production integration must independently observe
// actual native mirror and selected exit for both address families.
func cutoverLabProven(e cutoverLabEvidence, at time.Time, exit string) bool {
	if len(e.answers) == 0 || len(e.native) != len(e.answers) || at.IsZero() || exit == "" || (e.needV6 && !e.nativeV6Observed) {
		return false
	}
	seen := map[netip.Addr]bool{}
	for _, a := range e.answers {
		n, ok := e.native[a.address]
		if !a.address.IsValid() || seen[a.address] || !ok || n.address != a.address || !at.Before(a.expiry) || !at.Before(n.expiry) || n.expiry.After(a.expiry) || n.exit != exit {
			return false
		}
		seen[a.address] = true
	}
	return true
}

func TestDirectAlternateIngressCutoverModel(t *testing.T) {
	for _, scenario := range []string{"positive", "mirror_failed", "expired_ttl", "wrong_exit", "absent_ipv6_evidence", "native_rejected", "post_cutover_loss"} {
		t.Run(scenario, func(t *testing.T) {
			now := time.Unix(1000, 0)
			var mu sync.Mutex
			var local, global int
			seenPeers := map[netip.Addr]int{}
			native := map[netip.Addr]cutoverLabRow{}
			learn := func(rr dns.RR) {
				var a netip.Addr
				switch v := rr.(type) {
				case *dns.A:
					a, _ = netip.AddrFromSlice(v.A)
					a = a.Unmap()
				case *dns.AAAA:
					a, _ = netip.AddrFromSlice(v.AAAA)
				default:
					return
				}
				if scenario == "mirror_failed" {
					return
				}
				exit := "vpn"
				if scenario == "wrong_exit" {
					exit = "wan"
				}
				native[a] = cutoverLabRow{a, now.Add(time.Duration(rr.Header().Ttl) * time.Second), exit}
			}
			h := dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
				m := new(dns.Msg).SetReply(q)
				mu.Lock()
				defer mu.Unlock()
				if peer, err := netip.ParseAddrPort(w.RemoteAddr().String()); err == nil {
					seenPeers[peer.Addr().Unmap()]++
				}
				if len(q.Question) != 1 {
					m.Rcode = dns.RcodeRefused
					_ = w.WriteMsg(m)
					return
				}
				name := strings.ToLower(q.Question[0].Name)
				var rr string
				switch name {
				case "printer.home.arpa.":
					local++
					rr = name + " 30 IN A 192.0.2.10"
				case "10.2.0.192.in-addr.arpa.":
					local++
					rr = name + " 30 IN PTR printer.home.arpa."
				case "service.test.":
					global++
					if q.Question[0].Qtype == dns.TypeA {
						rr = name + " 15 IN A 198.51.100.27"
					} else if q.Question[0].Qtype == dns.TypeAAAA {
						rr = name + " 10 IN AAAA 2001:db8:40::27"
					}
				default:
					m.Rcode = dns.RcodeRefused
				}
				if rr != "" {
					v, e := dns.NewRR(rr)
					if e == nil {
						m.Answer = []dns.RR{v}
						if name == "service.test." {
							learn(v)
						}
					}
				}
				_ = w.WriteMsg(m)
			})
			// Both protocols on a single ALTERNATE loopback alias and port.
			tcp, e := net.Listen("tcp4", "127.0.0.2:0")
			if e != nil {
				t.Fatal(e)
			}
			udp, e := net.ListenPacket("udp4", tcp.Addr().String())
			if e != nil {
				tcp.Close()
				t.Fatal(e)
			}
			s1 := &dns.Server{Listener: tcp, Handler: h}
			s2 := &dns.Server{PacketConn: udp, Handler: h}
			start := func(s *dns.Server) {
				ready := make(chan struct{})
				s.NotifyStartedFunc = func() { close(ready) }
				go func() { _ = s.ActivateAndServe() }()
				<-ready
			}
			start(s1)
			start(s2)
			defer s1.Shutdown()
			defer s2.Shutdown()
			received := map[netip.Addr]cutoverLabRow{}
			for _, peer := range []string{"127.0.0.3", "127.0.0.4"} {
				for _, proto := range []string{"udp", "tcp"} {
					d := &net.Dialer{}
					if proto == "udp" {
						d.LocalAddr = &net.UDPAddr{IP: net.ParseIP(peer)}
					} else {
						d.LocalAddr = &net.TCPAddr{IP: net.ParseIP(peer)}
					}
					c := &dns.Client{Net: proto, Dialer: d, Timeout: time.Second}
					for _, q := range []struct {
						name string
						typ  uint16
					}{{"printer.home.arpa.", dns.TypeA}, {"10.2.0.192.in-addr.arpa.", dns.TypePTR}, {"service.test.", dns.TypeA}, {"service.test.", dns.TypeAAAA}} {
						r, _, e := c.Exchange(new(dns.Msg).SetQuestion(q.name, q.typ), tcp.Addr().String())
						if e != nil || r == nil || r.Rcode != dns.RcodeSuccess || len(r.Answer) != 1 || r.Answer[0].Header().Rrtype != q.typ {
							t.Fatal(q, r, e)
						}
						if q.name == "service.test." {
							var a netip.Addr
							switch v := r.Answer[0].(type) {
							case *dns.A:
								a, _ = netip.AddrFromSlice(v.A)
								a = a.Unmap()
							case *dns.AAAA:
								a, _ = netip.AddrFromSlice(v.AAAA)
							}
							received[a] = cutoverLabRow{address: a, expiry: now.Add(time.Duration(r.Answer[0].Header().Ttl) * time.Second)}
						}
					}
				}
			}
			mu.Lock()
			defer mu.Unlock()
			if local != 8 || global != 8 || len(received) != 2 || len(seenPeers) != 2 || seenPeers[netip.MustParseAddr("127.0.0.3")] != 8 || seenPeers[netip.MustParseAddr("127.0.0.4")] != 8 {
				t.Fatalf("split local/global %d/%d; addresses %d", local, global, len(received))
			}
			ev := cutoverLabEvidence{native: native, needV6: true, nativeV6Observed: scenario != "absent_ipv6_evidence"}
			for _, a := range received {
				ev.answers = append(ev.answers, a)
			}
			checkAt := now.Add(time.Second)
			if scenario == "expired_ttl" {
				checkAt = now.Add(16 * time.Second)
			}
			oldState := "old_dns_dhcp_ra"
			state := oldState
			nativeCommit := func() bool { return scenario != "native_rejected" }
			if cutoverLabProven(ev, checkAt, "vpn") && nativeCommit() {
				state = "new_dns_dhcp_ra"
				if scenario == "post_cutover_loss" {
					checkAt = now.Add(16 * time.Second)
				}
				if !cutoverLabProven(ev, checkAt, "vpn") {
					state = oldState
				}
			}
			want := oldState
			if scenario == "positive" {
				want = "new_dns_dhcp_ra"
			}
			if state != want {
				t.Fatal(fmt.Sprintf("state=%s want=%s", state, want))
			}
		})
	}
}
