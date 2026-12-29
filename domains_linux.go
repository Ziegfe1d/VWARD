//go:build linux

package main

import (
	"context"
	"encoding/binary"
	"net"
	"syscall"
	"time"
)

func packetDNS(p []byte, router net.IP) string {
	if len(p) < 14 {
		return ""
	}
	pos := 14
	var dst net.IP
	switch binary.BigEndian.Uint16(p[12:14]) {
	case 0x0800:
		if len(p) < 34 || p[14]>>4 != 4 || p[23] != 17 || binary.BigEndian.Uint16(p[20:22])&0x3fff != 0 {
			return ""
		}
		dst = net.IP(p[30:34])
		pos += int(p[14]&15) * 4
		total := int(binary.BigEndian.Uint16(p[16:18]))
		if pos < 34 || total < pos-14+8 || len(p) < 14+total {
			return ""
		}
		p = p[:14+total]
	case 0x86dd:
		if len(p) < 54 || p[14]>>4 != 6 || p[20] != 17 {
			return ""
		}
		dst = net.IP(p[38:54])
		pos = 54
		payload := int(binary.BigEndian.Uint16(p[18:20]))
		if payload < 8 || len(p) < pos+payload {
			return ""
		}
		p = p[:pos+payload]
	default:
		return ""
	}
	if !router.Equal(dst) || len(p) < pos+8 || binary.BigEndian.Uint16(p[pos+2:pos+4]) != 53 {
		return ""
	}
	n := int(binary.BigEndian.Uint16(p[pos+4 : pos+6]))
	if n < 8 || pos+n > len(p) {
		return ""
	}
	return readDNSQuestion(p[pos+8 : pos+n])
}

// Linux AF_PACKET protocol is a network-order uint16 on every CPU.
func htons16(v uint16) uint16 {
	var b [2]byte
	binary.BigEndian.PutUint16(b[:], v)
	return binary.NativeEndian.Uint16(b[:])
}
func captureDNS(ctx context.Context, lan string, router net.IP, out chan<- string, observe ...func(string)) error {
	iface, e := net.InterfaceByName(lan)
	if e != nil {
		return e
	}
	proto := htons16(3)
	fd, e := syscall.Socket(syscall.AF_PACKET, syscall.SOCK_RAW, int(proto))
	if e != nil {
		return e
	}
	defer syscall.Close(fd)
	if e = syscall.Bind(fd, &syscall.SockaddrLinklayer{Protocol: proto, Ifindex: iface.Index}); e != nil {
		return e
	}
	// Only non-fragmented UDP/53 to userspace; no broad traffic collection.
	bpf := []syscall.SockFilter{{Code: 0x28, K: 12}, {Code: 0x15, Jf: 5, K: 0x0800}, {Code: 0x30, K: 23}, {Code: 0x15, Jf: 9, K: 17}, {Code: 0xb1, K: 14}, {Code: 0x48, K: 16}, {Code: 0x15, Jt: 5, Jf: 6, K: 53}, {Code: 0x15, Jf: 5, K: 0x86dd}, {Code: 0x30, K: 20}, {Code: 0x15, Jf: 3, K: 17}, {Code: 0x28, K: 56}, {Code: 0x15, Jf: 1, K: 53}, {Code: 0x06, K: 1536}, {Code: 0x06, K: 0}}
	if e = syscall.AttachLsf(fd, bpf); e != nil {
		return e
	}
	tv := syscall.NsecToTimeval(int64(time.Second))
	if e = syscall.SetsockoptTimeval(fd, syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &tv); e != nil {
		return e
	}
	b := make([]byte, 1536)
	for ctx.Err() == nil {
		n, _, e := syscall.Recvfrom(fd, b, 0)
		if e == syscall.EAGAIN || e == syscall.EINTR {
			continue
		}
		if e != nil {
			return e
		}
		var observer func(string)
		if len(observe) > 0 {
			observer = observe[0]
		}
		publishDNSHost(packetDNS(b[:n], router), out, observer)
	}
	return nil
}
