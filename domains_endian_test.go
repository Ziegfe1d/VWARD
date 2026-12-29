package main

import (
	"encoding/binary"
	"testing"
)

func TestPacketProtocolHostToNetwork(t *testing.T) {
	for _, v := range []uint16{0, 3, 53, 0x0800, 0x86dd, 0xffff, 0x1234} {
		var a, b [2]byte
		binary.NativeEndian.PutUint16(a[:], htons16(v))
		binary.BigEndian.PutUint16(b[:], v)
		if a != b {
			t.Fatalf("protocol %04x encoded %x expected %x", v, a, b)
		}
	}
}
