package adaptive

import (
	"context"
	"encoding/binary"
	"net"
	"testing"
	"time"
)

func localAnswer(q []byte, mode string) []byte {
	a := append([]byte(nil), q...)
	a[2], a[3] = 0x81, 0x80
	qt := binary.BigEndian.Uint16(q[len(q)-4:])
	if mode == "servfail" && qt == 28 {
		a[3] = 0x82
		return a
	}
	if qt == 1 && mode == "no-A" {
		return a
	}
	if qt == 28 && mode != "mixed-sinkhole" {
		return a
	}
	a[7] = 1
	if mode == "cname-good" || mode == "cname-dangling" {
		// response owner is the original question, CNAME points at alias.example.com.
		dest := []byte{5, 'a', 'l', 'i', 'a', 's', 7, 'e', 'x', 'a', 'm', 'p', 'l', 'e', 3, 'c', 'o', 'm', 0}
		a = append(a, 0xc0, 12, 0, 5, 0, 1, 0, 0, 0, 60, 0, byte(len(dest)))
		off := len(a)
		a = append(a, dest...)
		if mode == "cname-dangling" {
			return a
		}
		a[7] = 2
		a = append(a, byte(0xc0|(off>>8)), byte(off), 0, 1, 0, 1, 0, 0, 0, 60, 0, 4, 192, 0, 2, 8)
		return a
	}
	if mode == "malformed-size" {
		a = append(a, 0xc0, 12, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4, 192)
		return a
	}

	if mode == "wrong-id" {
		a[1] ^= 1
	}
	if mode == "truncated" {
		a[2] |= 2
	}
	if mode == "wrong-question" {
		a[13] = 'x'
	}
	if mode == "wrong-owner" {
		a = append(a, 1, 'x', 0)
	} else if mode == "loop" {
		pos := len(a)
		a = append(a, byte(0xc0|(pos>>8)), byte(pos))
	} else {
		a = append(a, 0xc0, 12)
	}
	a = append(a, byte(qt>>8), byte(qt), 0, 1, 0, 0, 0, 60)
	if qt == 1 {
		a = append(a, 0, 4, 192, 0, 2, 8)
	} else {
		a = append(a, 0, 16)
		a = append(a, make([]byte, 16)...)
	}
	return a
}
func TestLocalDNSWireExplicitResolver(t *testing.T) {
	for _, tc := range []struct {
		mode string
		good bool
	}{{"healthy", true}, {"cname-good", true}, {"cname-dangling", false}, {"no-A", false}, {"malformed-size", false}, {"servfail", false}, {"wrong-id", false}, {"wrong-question", false}, {"wrong-owner", false}, {"loop", false}, {"truncated", false}, {"mixed-sinkhole", false}} {
		t.Run(tc.mode, func(t *testing.T) {
			pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer pc.Close()
			count := make(chan int, 2)
			go func() {
				buf := make([]byte, 4096)
				for i := 0; i < 2; i++ {
					n, addr, err := pc.ReadFrom(buf)
					if err != nil {
						return
					}
					count <- 1
					pc.WriteTo(localAnswer(buf[:n], tc.mode), addr)
				}
			}()
			p := NewProber(time.Second, "")
			// Deliberate local port injection only in test; production accepts profile IPv4 at port 53.
			p.localDNSTarget = pc.LocalAddr().String()
			ips, err := p.LookupLocal(context.Background(), "sample.example.com")
			if good := localDNSAvailable(ips, err); good != tc.good {
				t.Fatalf("local proof good=%v ips=%v err=%v", good, ips, err)
			}
			if len(count) == 0 {
				t.Fatal("no actual local wire query")
			}
		})
	}
}
func TestLocalDNSNeverUsesHostsOrFallback(t *testing.T) {
	p := NewProber(time.Second, "")
	p.ConfigureLocalDNSProof("")
	if ips, err := p.LookupLocal(context.Background(), "localhost"); err == nil || len(ips) > 0 {
		t.Fatal("no explicit resolver must HOLD", ips, err)
	}
}
