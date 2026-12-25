package main

import (
	"encoding/binary"
	"net"
	"net/netip"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// RTM_GETNEIGH is a bounded read of the kernel neighbor table, never a
// neighbor write or active solicitation. Only a matching complete IPv6
// unicast MAC on the chosen interface is evidence. Missing data is unknown.
func parseDirectNDPRow(raw []byte, index int) (netip.Addr, string, bool) {
	a, m, ok, _ := parseDirectNDPFrame(raw, index)
	return a, m, ok
}
func parseDirectNDPFrame(raw []byte, index int) (netip.Addr, string, bool, bool) {
	// Last bool marks a complete row. A malformed row on the selected interface
	// makes the whole observation unverified, rather than silently omitting a
	// potentially conflicting duplicate.
	if len(raw) < 12 {
		return netip.Addr{}, "", false, false
	}
	if raw[0] != unix.AF_INET6 || int(int32(binary.NativeEndian.Uint32(raw[4:]))) != index {
		return netip.Addr{}, "", false, true
	}
	state := binary.NativeEndian.Uint16(raw[8:])
	var dst netip.Addr
	mac := ""
	bad := raw[10]&unix.NTF_PROXY != 0 || raw[11] != unix.RTN_UNICAST
	seenDst, seenMAC := false, false
	for b := raw[12:]; len(b) > 0; {
		if len(b) < 4 {
			return netip.Addr{}, "", false, false
		}
		l := int(binary.NativeEndian.Uint16(b))
		typ := binary.NativeEndian.Uint16(b[2:]) & 0x3fff
		pad := (l + 3) &^ 3
		if l < 4 || pad > len(b) {
			return netip.Addr{}, "", false, false
		}
		v := b[4:l]
		b = b[pad:]
		switch typ {
		case unix.NDA_DST:
			if seenDst || len(v) != 16 {
				return netip.Addr{}, "", false, false
			}
			seenDst = true
			dst, _ = netip.AddrFromSlice(v)
		case unix.NDA_LLADDR:
			if seenMAC || len(v) != 6 {
				bad = true
				continue
			}
			seenMAC = true
			m := net.HardwareAddr(v)
			if m[0]&1 != 0 || m.String() == "00:00:00:00:00:00" {
				bad = true
				continue
			}
			mac = m.String()
		}
	}
	if !seenDst {
		return netip.Addr{}, "", false, false
	}
	if !directLANAddress(dst) || !dst.Is6() {
		return netip.Addr{}, "", false, true
	}
	if bad || !seenMAC || state&(unix.NUD_REACHABLE|unix.NUD_STALE|unix.NUD_DELAY|unix.NUD_PROBE|unix.NUD_PERMANENT) == 0 || state&(unix.NUD_INCOMPLETE|unix.NUD_FAILED) != 0 {
		mac = ""
	}
	return dst, mac, true, true
}
func readDirectNDP(iface string) map[netip.Addr]string {
	i, e := net.InterfaceByName(iface)
	if e != nil || i.Index <= 0 {
		return nil
	}
	fd, e := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_ROUTE)
	if e != nil {
		return nil
	}
	defer unix.Close(fd)
	if e = unix.Bind(fd, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); e != nil {
		return nil
	}
	tv := unix.NsecToTimeval(int64(250 * time.Millisecond))
	if unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &tv) != nil {
		return nil
	}
	b := make([]byte, 28)
	binary.NativeEndian.PutUint32(b, uint32(len(b)))
	binary.NativeEndian.PutUint16(b[4:], unix.RTM_GETNEIGH)
	binary.NativeEndian.PutUint16(b[6:], unix.NLM_F_REQUEST|unix.NLM_F_DUMP)
	binary.NativeEndian.PutUint32(b[8:], 1)
	b[16] = unix.AF_INET6
	binary.NativeEndian.PutUint32(b[20:], uint32(i.Index))
	if unix.Sendto(fd, b, 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}) != nil {
		return nil
	}
	buf := make([]byte, 65536)
	total := 0
	out := map[netip.Addr]string{}
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		n, _, flags, from, e := unix.Recvmsg(fd, buf, nil, 0)
		if e != nil {
			return nil
		}
		src, ok := from.(*unix.SockaddrNetlink)
		if !ok || src.Pid != 0 || src.Groups != 0 || flags&unix.MSG_TRUNC != 0 || n <= 0 {
			return nil
		}
		total += n
		if total > 65536 {
			return nil
		}
		rows, e := syscall.ParseNetlinkMessage(buf[:n])
		if e != nil {
			return nil
		}
		for _, r := range rows {
			if r.Header.Seq != 1 || r.Header.Flags&unix.NLM_F_DUMP_INTR != 0 {
				return nil
			}
			switch r.Header.Type {
			case unix.NLMSG_DONE:
				if len(r.Data) != 0 && (len(r.Data) < 4 || binary.NativeEndian.Uint32(r.Data) != 0) {
					return nil
				}
				current, e := net.InterfaceByName(iface)
				if e != nil || current.Index != i.Index {
					return nil
				}
				return out
			case unix.RTM_NEWNEIGH:
				a, m, ok, complete := parseDirectNDPFrame(r.Data, i.Index)
				if !complete {
					return nil
				}
				if ok {
					if _, seen := out[a]; seen {
						m = ""
					}
					out[a] = m
				}
			default:
				return nil
			}
		}
	}
	return nil
}
