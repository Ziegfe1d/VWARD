//go:build linux

package netutil

import (
	"encoding/binary"
	"golang.org/x/sys/unix"
	"net/netip"
	"testing"
	"unsafe"
)

func pktInfo(level, typ int32, b []byte) []byte {
	raw := make([]byte, unix.CmsgSpace(len(b)))
	h := (*unix.Cmsghdr)(unsafe.Pointer(&raw[0]))
	h.Level = level
	h.Type = typ
	h.SetLen(unix.CmsgLen(len(b)))
	copy(raw[unix.CmsgLen(0):], b)
	return raw
}
func TestVWARDIngressPacketInfoEvidence(t *testing.T) {
	a4 := netip.MustParseAddr("192.0.2.1")
	a6 := netip.MustParseAddr("fd00::1")
	v4 := make([]byte, 12)
	binary.NativeEndian.PutUint32(v4, 7)
	copy(v4[8:], a4.AsSlice())
	v6 := make([]byte, 20)
	copy(v6, a6.AsSlice())
	binary.NativeEndian.PutUint32(v6[16:], 8)
	p4 := pktInfo(unix.IPPROTO_IP, unix.IP_PKTINFO, v4)
	p6 := pktInfo(unix.IPPROTO_IPV6, unix.IPV6_PKTINFO, v6)
	for _, tc := range []struct {
		oob   []byte
		flags int
		dst   netip.Addr
		want  int
	}{{p4, 0, a4, 7}, {p6, 0, a6, 8}, {p4, unix.MSG_CTRUNC, a4, 0}, {p6, unix.MSG_TRUNC, a6, 0}, {nil, 0, a4, 0}, {p4, 0, a6, 0}, {append(append([]byte{}, p4...), p4...), 0, a4, 0}, {append(append([]byte{}, p4...), p6...), 0, a4, 0}, {p4[:unix.CmsgLen(0)+2], 0, a4, 0}} {
		if got := udpIngressIndex(tc.oob, tc.flags, tc.dst); got != tc.want {
			t.Fatal(got, tc.want)
		}
	}
}
