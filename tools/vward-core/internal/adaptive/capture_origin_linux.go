package adaptive

import (
	"errors"
	"net"
	"net/netip"
	"syscall"
	"time"
)

const (
	captureOriginRefresh    = 30 * time.Second
	captureAmbiguousRefresh = time.Minute
	captureFreshOrigin      = 5 * time.Second
)

// Snapshot only the router's own kernel interface identities. This is not a
// list of LAN clients and does not request RCI, DNS or other network services.
type captureSelfInventory struct {
	ips  map[netip.Addr]bool
	macs map[[6]byte]bool
}

func readCaptureSelfInventory(bound int) (*captureSelfInventory, error) {
	no := errors.New("capture local origin inventory unavailable")
	ifaces, e := net.Interfaces()
	if e != nil || len(ifaces) == 0 || len(ifaces) > 256 {
		return nil, no
	}
	addrs, e := net.InterfaceAddrs()
	if e != nil || len(addrs) == 0 || len(addrs) > 4096 {
		return nil, no
	}
	s := &captureSelfInventory{ips: make(map[netip.Addr]bool, len(addrs)), macs: make(map[[6]byte]bool, len(ifaces))}
	found := false
	for _, i := range ifaces {
		if i.Index == bound {
			found = i.Flags&net.FlagUp != 0 && (i.Flags&net.FlagLoopback != 0 || len(i.HardwareAddr) == 6)
		}
		if len(i.HardwareAddr) == 6 {
			s.macs[[6]byte(i.HardwareAddr)] = true
		}
	}
	if !found {
		return nil, no
	}
	for _, a := range addrs {
		var raw net.IP
		switch x := a.(type) {
		case *net.IPNet:
			raw = x.IP
		case *net.IPAddr:
			raw = x.IP
		default:
			return nil, no
		}
		ip, ok := netip.AddrFromSlice(raw)
		if !ok {
			return nil, no
		}
		ip = ip.Unmap()
		if !ip.IsUnspecified() {
			s.ips[ip] = true
		}
	}
	if len(s.ips) == 0 {
		return nil, no
	}
	return s, nil
}

type captureOriginGuard struct {
	load          func() (*captureSelfInventory, error)
	self          *captureSelfInventory
	next          time.Time
	lastRefresh   time.Time
	nextAmbiguous time.Time
}

// Routine refresh once per 30s during the existing receive loop, including
// on timeout. A rare ambiguous local-MAC frame can request a bounded recheck. A failed refresh invalidates the old snapshot immediately: no
// uncertain packet may lead to automatic routing. DNS forwarding is unaffected.
func (g *captureOriginGuard) refresh(now time.Time) bool {
	if now.Before(g.next) {
		return g.self != nil
	}
	g.next = now.Add(captureOriginRefresh)
	g.lastRefresh = now
	g.self = nil
	if g.load == nil {
		return false
	}
	s, e := g.load()
	if e != nil || s == nil || len(s.ips) == 0 || s.macs == nil {
		return false
	}
	g.self = s
	return true
}

// A local MAC on an outgoing frame may be the router's L3 forwarding of a
// client's original IP, not a local query. An ambiguous frame can refresh
// local addresses once per minute (and never within 5s of the last attempt).
// If the source remains foreign in a verified snapshot, preserve discovery;
// MAC alone is not proof of self origin. A brief address-change window remains.
func (g *captureOriginGuard) recheckAmbiguous(now time.Time) bool {
	if now.Before(g.lastRefresh.Add(captureFreshOrigin)) || now.Before(g.nextAmbiguous) {
		return g.self != nil
	}
	g.nextAmbiguous = now.Add(captureAmbiguousRefresh)
	g.next = now
	return g.refresh(now)
}

// Distinguish router-origin traffic without suppressing a legitimate client's
// DNS simply because a Linux bridge reports a forwarded frame as outgoing.
// A positively observed own source IP is denied; never discard by MAC alone.
func (c *Capture) admitPacket(frame []byte, link *syscall.SockaddrLinklayer, now time.Time) string {
	if !c.origins.refresh(now) || link == nil || link.Ifindex != c.ifIndex || link.Pkttype > syscall.PACKET_OUTGOING {
		return ""
	}
	name, source := queryNameSource(frame)
	if name == "" || !source.IsValid() || source.IsUnspecified() || source.IsLoopback() || source.IsMulticast() || c.origins.self.ips[source] {
		return ""
	}
	if link.Pkttype == syscall.PACKET_OUTGOING && c.origins.self.macs[[6]byte(frame[6:12])] {
		if !c.origins.recheckAmbiguous(now) || c.origins.self.ips[source] {
			return ""
		}
	}
	return name
}
