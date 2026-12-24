package main

import (
	"net"
	"net/netip"

	"github.com/AdguardTeam/dnsproxy/proxy"
	"golang.org/x/sys/unix"
)

// directTransportEvidence is local transport evidence, not a DNS-message field.
// A connected TCP socket may confirm its peer on the exact listen address.
// UDP additionally needs a socket already bound to the receiving interface.
// The pinned dnsproxy does not expose per-packet interface information or an
// interface-binding option. Its ordinary UDP listeners remain unknown.
type directTransportEvidence struct {
	tcp   bool
	iface string
}

func (e directTransportEvidence) verified() bool { return e.tcp || e.iface != "" }

func observeDirectTransport(req *proxy.DNSContext, address netip.Addr) (e directTransportEvidence) {
	if req == nil || req.Conn == nil || !address.IsValid() || address.IsUnspecified() || !req.Addr.IsValid() || req.Addr.Port() == 0 {
		return e
	}
	if local := req.Conn.LocalAddr(); local != nil {
		ap, err := netip.ParseAddrPort(local.String())
		if err != nil || ap.Port() == 0 || ap.Addr().Unmap() != address {
			return e
		}
	} else {
		return e
	}
	if req.Proto == proxy.ProtoTCP {
		if remote := req.Conn.RemoteAddr(); remote != nil {
			ap, err := netip.ParseAddrPort(remote.String())
			e.tcp = err == nil && ap == req.Addr
		}
		return e
	}
	if req.Proto != proxy.ProtoUDP {
		return e
	}
	udp, ok := req.Conn.(*net.UDPConn)
	if !ok {
		return e
	}
	// Linux resolves SO_BINDTODEVICE to a kernel interface index. Read the
	// actual bound device; do not infer it from destination IP, routing/ARP or
	// a claimed DNS/EDNS field and do not change a live socket's binding.
	raw, err := udp.SyscallConn()
	if err != nil {
		return e
	}
	var name string
	var getErr error
	if raw.Control(func(fd uintptr) {
		name, getErr = unix.GetsockoptString(int(fd), unix.SOL_SOCKET, unix.SO_BINDTODEVICE)
	}) == nil && getErr == nil && name != "" && len(name) < 16 {
		e.iface = name
	}
	return e
}
