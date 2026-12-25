package main

import (
	"errors"
	"net"
	"net/netip"
	"syscall"

	"github.com/AdguardTeam/dnsproxy/proxy"
	"golang.org/x/sys/unix"
)

// directTransportEvidence is local transport evidence, not a DNS-message field.
// A connected TCP socket may confirm its peer on the exact listen address.
// UDP requires trustworthy per-packet kernel IFINDEX and destination, or a
// socket independently bound to the receiving interface. Missing or
// contradictory transport metadata never identifies a device.
type directTransportEvidence struct {
	tcp   bool
	iface string
	index int
}

func (e directTransportEvidence) verified() bool { return e.tcp || e.iface != "" || e.index > 0 }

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
			if c, ok := req.Conn.(*net.TCPConn); ok && e.tcp {
				e.iface = observedBoundInterface(c)
			}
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
	// dnsproxy preserves its original packet path and now exposes the complete
	// received kernel packet-info IfIndex and destination. Never inspect EDNS.
	if req.UDPIngressIfIndex > 0 {
		if req.UDPIngressDestination == address {
			e.index = req.UDPIngressIfIndex
		}
		return e
	}
	// Linux resolves SO_BINDTODEVICE to a kernel interface index. Read the
	// actual bound device; do not infer it from destination IP, routing/ARP or
	// a claimed DNS/EDNS field and do not change a live socket's binding.
	e.iface = observedBoundInterface(udp)
	return e
}
func observedBoundInterface(c syscall.Conn) string {
	raw, err := c.SyscallConn()
	if err != nil {
		return ""
	}
	var name string
	var getErr error
	if raw.Control(func(fd uintptr) { name, getErr = unix.GetsockoptString(int(fd), unix.SOL_SOCKET, unix.SO_BINDTODEVICE) }) == nil && getErr == nil && name != "" && len(name) < 16 {
		return name
	}
	return ""
}

// Plain DNS listener must be exclusive and kernel device-bound before bind.
func directBoundListenConfig(iface string) *net.ListenConfig {
	return &net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error {
		var e error
		if e2 := c.Control(func(fd uintptr) {
			e = unix.SetsockoptString(int(fd), unix.SOL_SOCKET, unix.SO_BINDTODEVICE, iface)
			if e == nil {
				e = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_REUSEPORT, 0)
			}
			if e == nil {
				e = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_REUSEADDR, 0)
			}
		}); e2 != nil {
			return e2
		}
		return e
	}, KeepAliveConfig: net.KeepAliveConfig{Enable: true}}
}

// stockLANListenConfig is diagnostic-only. Linux local delivery to a LAN
// address retains the LAN route's owning interface, but skb->dev is lo for
// actual local traffic. Kernel BPF rejects external packets before userspace;
// source IP or IP_PKTINFO alone cannot distinguish that path from spoofing.
func stockLANListenConfig(lanDevice string, loIndex int) (*net.ListenConfig, error) {
	if lanDevice == "" || loIndex <= 0 || uint64(loIndex) > uint64(^uint32(0)) {
		return nil, errors.New("invalid stock LAN kernel guard")
	}
	lc := directBoundListenConfig(lanDevice)
	base := lc.Control
	lc.Control = func(network, address string, c syscall.RawConn) error {
		if e := base(network, address, c); e != nil {
			return e
		}
		// SKF_AD_OFF + SKF_AD_IFINDEX: actual skb device, not IP_PKTINFO orig_oif.
		instructions := []unix.SockFilter{{Code: 0x20, K: 0xfffff008}, {Code: 0x15, Jf: 1, K: uint32(loIndex)}, {Code: 0x06, K: 0xffffffff}, {Code: 0x06, K: 0}}
		var e error
		if e2 := c.Control(func(fd uintptr) {
			e = unix.SetsockoptSockFprog(int(fd), unix.SOL_SOCKET, unix.SO_ATTACH_FILTER, &unix.SockFprog{Len: uint16(len(instructions)), Filter: &instructions[0]})
			if e == nil {
				e = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_LOCK_FILTER, 1)
			}
			if e == nil {
				var locked int
				locked, e = unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_LOCK_FILTER)
				if e == nil && locked != 1 {
					e = errors.New("stock LAN socket filter lock unavailable")
				}
			}
		}); e2 != nil {
			return e2
		}
		return e
	}
	return lc, nil
}

// Independent kernel readback on the bound UDP socket and accepted TCP child.
func stockLANFilterLocked(c syscall.Conn, lanDevice string) bool {
	if observedBoundInterface(c) != lanDevice {
		return false
	}
	raw, e := c.SyscallConn()
	if e != nil {
		return false
	}
	var lock int
	var readErr error
	return raw.Control(func(fd uintptr) { lock, readErr = unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_LOCK_FILTER) }) == nil && readErr == nil && lock == 1
}
