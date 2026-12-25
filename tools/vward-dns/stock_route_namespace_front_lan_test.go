//go:build vward_stock_route_lan

package main

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"sync/atomic"
	"syscall"

	"github.com/AdguardTeam/dnsproxy/proxy"
)

// Test-only adapter for the candidate. This tag is not supported on C19.
func stockRouteNamespaceFront(l *frontLive, f *globalFilterController) (*proxy.Proxy, error) {
	switch address := os.Getenv("VWARD_STOCK_ROUTE_FRONT_ADDR"); address {
	case "", "127.0.0.1":
		return newFrontProxy(65155, l, f, "")
	case "192.168.90.1":
		a := netip.MustParseAddr(address)
		p, err := newFrontProxyAt(a, "lan0", 65155, l, f, "")
		if err != nil {
			return nil, err
		}
		handler := p.RequestHandler
		// Fresh file per isolated phase; it is an observation of handler entry,
		// not a product metric or artificial acceptance hook.
		path := os.Getenv("VWARD_STOCK_ROUTE_HANDLER_LOG")
		if path == "" {
			return nil, errors.New("missing isolated handler observation log")
		}
		entries, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|os.O_APPEND, 0600)
		if err != nil {
			return nil, err
		}
		var first atomic.Int32
		p.RequestHandler = func(p *proxy.Proxy, r *proxy.DNSContext) error {
			if _, e := entries.WriteString("1\n"); e != nil {
				return e
			}
			// Test-only, bounded observation of actual kernel transport and
			// response. Delegate unchanged to the production handler.
			if first.Add(1) > 4 {
				return handler(p, r)
			}
			transport := observeDirectTransport(r, a)
			bound := ""
			if c, ok := r.Conn.(syscall.Conn); ok {
				bound = observedBoundInterface(c)
			}
			var local, remote any
			if r.Conn != nil {
				local, remote = r.Conn.LocalAddr(), r.Conn.RemoteAddr()
			}
			fmt.Fprintf(os.Stderr, "STOCK_LAN_TRANSPORT proto=%s source=%s local=%v peer=%v conn=%T bound=%q tcp_peer_equal=%t ingress_iface=%q ingress_index=%d packet_index=%d packet_dst=%s\n", r.Proto, r.Addr, local, remote, r.Conn, bound, transport.tcp, transport.iface, transport.index, r.UDPIngressIfIndex, r.UDPIngressDestination)
			e := handler(p, r)
			rcode := -1
			if r.Res != nil {
				rcode = r.Res.Rcode
			}
			fmt.Fprintf(os.Stderr, "STOCK_LAN_RESPONSE rcode=%d error=%v\n", rcode, e)
			return e
		}
		return p, nil
	default:
		return nil, errors.New("invalid isolated stock front test address")
	}
}
