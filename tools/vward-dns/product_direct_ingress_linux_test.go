//go:build linux

package main

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"syscall"
	"testing"
	"time"

	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filtermeter"
	"github.com/miekg/dns"
	"golang.org/x/sys/unix"
)

// A real UDP kernel socket and actual received peer. The loopback test
// deliberately does not claim that a real router can bind the existing proxy
// to the LAN interface before listening or that loopback is an admitted LAN.
func TestDirectUDPTransportEvidence(t *testing.T) {
	local := netip.MustParseAddr("127.0.0.2")
	actual := netip.MustParseAddr("127.0.0.3")
	for _, bound := range []bool{false, true} {
		name := "unbound"
		if bound {
			name = "interface_bound"
		}
		t.Run(name, func(t *testing.T) {
			cfg := net.ListenConfig{}
			if bound {
				cfg.Control = func(_, _ string, raw syscall.RawConn) error {
					var setErr error
					if e := raw.Control(func(fd uintptr) { setErr = unix.SetsockoptString(int(fd), unix.SOL_SOCKET, unix.SO_BINDTODEVICE, "lo") }); e != nil {
						return e
					}
					return setErr
				}
			}
			conn, e := cfg.ListenPacket(context.Background(), "udp4", "127.0.0.2:0")
			if e != nil {
				if bound && (errors.Is(e, syscall.EPERM) || errors.Is(e, syscall.EACCES) || errors.Is(e, syscall.ENOPROTOOPT)) {
					t.Skipf("host cannot create interface-bound fixture socket: %v", e)
				}
				t.Fatal(e)
			}
			defer conn.Close()
			udp := conn.(*net.UDPConn)
			c, e := net.DialUDP("udp4", &net.UDPAddr{IP: actual.AsSlice()}, udp.LocalAddr().(*net.UDPAddr))
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			msg := new(dns.Msg).SetQuestion("ads.example.test.", dns.TypeA)
			msg.SetEdns0(1232, false)
			msg.IsEdns0().Option = append(msg.IsEdns0().Option, &dns.EDNS0_SUBNET{Code: dns.EDNS0SUBNET, Family: 1, SourceNetmask: 32, Address: net.IPv4(192, 168, 9, 99)})
			wire, e := msg.Pack()
			if e != nil {
				t.Fatal(e)
			}
			if _, e = c.Write(wire); e != nil {
				t.Fatal(e)
			}
			buf := make([]byte, 1500)
			_ = udp.SetReadDeadline(time.Now().Add(time.Second))
			n, peer, e := udp.ReadFromUDPAddrPort(buf)
			if e != nil || peer.Addr().Unmap() != actual {
				t.Fatal(peer, e)
			}
			var received dns.Msg
			if e = received.Unpack(buf[:n]); e != nil {
				t.Fatal(e)
			}
			req := &proxy.DNSContext{Proto: proxy.ProtoUDP, Addr: peer, Conn: udp, Req: &received}
			got := observeDirectTransport(req, local)
			if got.verified() != bound || got.tcp || (bound && got.iface != "lo") {
				t.Fatal(got)
			}
			if observeDirectTransport(req, netip.IPv4Unspecified()).verified() || observeDirectTransport(req, netip.MustParseAddr("127.0.0.9")).verified() {
				t.Fatal("wildcard or wrong listen address attributed")
			}
			req.Conn = nil
			if observeDirectTransport(req, local).verified() {
				t.Fatal("payload identity accepted without socket")
			}
		})
	}
}

// Synthetic inventory/ARP snapshot: transport proof must match its interface;
// source address, EDNS and peer declaration alone are never sufficient.
func TestDirectUDPInventoryEvidence(t *testing.T) {
	a := netip.MustParseAddr("192.168.9.2")
	b := netip.MustParseAddr("192.168.9.3")
	relay := netip.MustParseAddr("192.168.9.4")
	d := &directInventory{iface: "br0", address: netip.MustParseAddr("192.168.9.1"), expires: time.Now().Add(time.Minute), checked: time.Now(), valid: true, clients: map[netip.Addr]directClient{a: {11, "02:00:00:00:00:11"}, b: {22, "02:00:00:00:00:22"}}, peers: map[netip.Addr]string{a: "02:00:00:00:00:11", b: "02:00:00:00:00:22"}, relays: map[netip.Addr]bool{relay: true}}
	for _, tc := range []struct {
		ip        netip.Addr
		transport directTransportEvidence
		allowed   bool
		id        filtermeter.ID
	}{
		{a, directTransportEvidence{iface: "br0"}, true, 11}, {b, directTransportEvidence{iface: "br0"}, true, 22}, {a, directTransportEvidence{iface: "br1"}, true, 0}, {b, directTransportEvidence{}, true, 0}, {relay, directTransportEvidence{iface: "br0"}, false, 0},
	} {
		if ok, id := d.peer(tc.ip, tc.transport); ok != tc.allowed || id != tc.id {
			t.Fatal(tc, ok, id)
		}
	}
	delete(d.peers, a)
	if ok, id := d.peer(a, directTransportEvidence{iface: "br0"}); !ok || id != 0 {
		t.Fatal("no L2 proof", ok, id)
	}
	d.peers[a] = "02:00:00:00:00:ff"
	if ok, id := d.peer(a, directTransportEvidence{iface: "br0"}); ok || id != 0 {
		t.Fatal("contradictory link-layer identity", ok, id)
	}
	d.expires = time.Now().Add(-time.Second)
	if ok, id := d.peer(b, directTransportEvidence{iface: "br0"}); ok || id != 0 {
		t.Fatal("expired", ok, id)
	}
}
