//go:build linux

package netutil

import (
	"encoding/binary"
	"golang.org/x/sys/unix"
	"net/netip"
)

// udpIngressIndex exposes only complete, unambiguous received kernel metadata.
// The previous destination selection and UDP response behavior are unchanged.
func udpIngressIndex(oob []byte, flags int, want netip.Addr) int {
	if flags&(unix.MSG_CTRUNC|unix.MSG_TRUNC) != 0 || !want.IsValid() {
		return 0
	}
	ms, e := unix.ParseSocketControlMessage(oob)
	if e != nil {
		return 0
	}
	var found int
	seen4, seen6 := false, false
	for _, m := range ms {
		var dst netip.Addr
		var idx uint32
		switch {
		case m.Header.Level == unix.IPPROTO_IP && m.Header.Type == unix.IP_PKTINFO:
			if seen4 || len(m.Data) != 12 {
				return 0
			}
			seen4 = true
			idx = binary.NativeEndian.Uint32(m.Data)
			dst, _ = netip.AddrFromSlice(m.Data[8:12])
		case m.Header.Level == unix.IPPROTO_IPV6 && m.Header.Type == unix.IPV6_PKTINFO:
			if seen6 || len(m.Data) != 20 {
				return 0
			}
			seen6 = true
			idx = binary.NativeEndian.Uint32(m.Data[16:20])
			dst, _ = netip.AddrFromSlice(m.Data[:16])
			dst = dst.Unmap()
		default:
			continue
		}
		if idx == 0 || idx > 0x7fffffff || dst != want.Unmap() || (found != 0 && found != int(idx)) {
			return 0
		}
		found = int(idx)
	}
	return found
}
