//go:build linux

package adaptive

import (
	"context"
	"errors"
	"net/netip"
	"syscall"
	"testing"
	"time"
)

var testRouterMAC = [6]byte{2, 0, 0, 0, 0, 1}
var testClientMAC = [6]byte{2, 0, 0, 0, 0, 2}

func captureOriginFrame(host, src, dst string, qt uint16, mac [6]byte) []byte {
	s, d := netip.MustParseAddr(src), netip.MustParseAddr(dst)
	payload := udp(dnsQuery(host, qt, false), 53)
	var frame []byte
	if s.Is4() {
		frame = ipv4Frame(payload, false)
		copy(frame[26:30], s.AsSlice())
		copy(frame[30:34], d.AsSlice())
	} else {
		frame = ipv6Frame(payload)
		copy(frame[22:38], s.AsSlice())
		copy(frame[38:54], d.AsSlice())
	}
	copy(frame[6:12], mac[:])
	return frame
}

func captureFixtureIPSet(names ...string) map[netip.Addr]bool {
	ips := map[netip.Addr]bool{}
	for _, name := range names {
		ips[netip.MustParseAddr(name)] = true
	}
	return ips
}
func captureFixtureInventory(names ...string) *captureSelfInventory {
	return &captureSelfInventory{ips: captureFixtureIPSet(names...), macs: map[[6]byte]bool{testRouterMAC: true}}
}
func testCaptureOriginAdmission(frame []byte, packetType uint8) string {
	c := Capture{ifIndex: 4, origins: captureOriginGuard{load: func() (*captureSelfInventory, error) {
		return captureFixtureInventory("192.168.1.1", "10.1.30.1", "fd00::1", "fe80::1"), nil
	}}}
	return c.admitPacket(frame, &syscall.SockaddrLinklayer{Ifindex: 4, Pkttype: packetType}, time.Unix(1000, 0))
}

func TestCaptureOriginAdmissionToWriter(t *testing.T) {
	const host = "selfprobe.example.com"
	for _, x := range []struct {
		name, src, dst string
		qt             uint16
		mac            [6]byte
		pt             uint8
		want           bool
	}{
		{"native IPv4 client", "192.168.1.71", "192.168.1.1", 1, testClientMAC, syscall.PACKET_HOST, true},
		{"external DNS client", "192.168.1.71", "9.9.9.10", 1, testClientMAC, syscall.PACKET_HOST, true},
		{"IPv6 native client", "fd00::2", "fd00::1", 28, testClientMAC, syscall.PACKET_HOST, true},
		{"IPv6 external HTTPS lookup", "fd00::2", "2606:4700::1111", 65, testClientMAC, syscall.PACKET_HOST, true},
		{"IPv6 link local client", "fe80::2", "fe80::1", 28, testClientMAC, syscall.PACKET_HOST, true},
		{"bridged outgoing client", "10.1.30.119", "9.9.9.10", 1, testClientMAC, syscall.PACKET_OUTGOING, true},
		{"router own LAN source", "192.168.1.1", "192.168.1.2", 1, testRouterMAC, syscall.PACKET_OUTGOING, false},
		{"router own other LAN source", "10.1.30.1", "192.168.1.2", 1, testRouterMAC, syscall.PACKET_OUTGOING, false},
		{"router source native query", "192.168.1.1", "192.168.1.1", 1, testRouterMAC, syscall.PACKET_HOST, false},
		{"router IPv6 source", "fd00::1", "2606:4700::1111", 28, testRouterMAC, syscall.PACKET_OUTGOING, false},
		{"router link local source", "fe80::1", "fe80::2", 65, testRouterMAC, syscall.PACKET_HOST, false},
		{"routed outgoing client local MAC", "192.168.1.200", "192.168.1.2", 1, testRouterMAC, syscall.PACKET_OUTGOING, true},
		{"foreign inbound reused local MAC", "192.168.1.200", "192.168.1.2", 1, testRouterMAC, syscall.PACKET_HOST, true},
		{"unspecified source", "0.0.0.0", "192.168.1.1", 1, testClientMAC, syscall.PACKET_HOST, false},
		{"loopback source", "127.0.0.2", "192.168.1.1", 1, testClientMAC, syscall.PACKET_HOST, false},
	} {
		t.Run(x.name, func(t *testing.T) {
			name := testCaptureOriginAdmission(captureOriginFrame(host, x.src, x.dst, x.qt, x.mac), x.pt)
			w, r := writer(t, cfgText)
			if name != "" {
				e, _ := engine(map[string][]Verdict{"ppp0 " + host: {B, B}, "opkgtun4 " + host: {O, O}, "ppp0 ya.ru": {O}})
				res := e.Check(context.Background(), name)
				if res.Outcome != Add || res.Ad != "" {
					t.Fatal(res)
				}
				out, err := w.Add([]string{res.Host}, time.Unix(1000, 0))
				if err != nil || len(out.Added) != 1 {
					t.Fatal(out, err)
				}
			}
			if got := len(r.batches) == 1; got != x.want {
				t.Fatalf("origin admitted to real writer model=%v, want=%v; name=%q commands=%v", got, x.want, name, r.batches)
			}
		})
	}
}

func TestCaptureOriginRefreshFailureAndRecovery(t *testing.T) {
	start := time.Unix(1000, 0)
	calls := 0
	c := Capture{ifIndex: 4, origins: captureOriginGuard{load: func() (*captureSelfInventory, error) {
		calls++
		switch calls {
		case 1:
			return captureFixtureInventory("192.168.1.1"), nil
		case 2:
			return nil, errors.New("kernel inventory unavailable")
		default:
			return captureFixtureInventory("192.168.1.1", "192.168.1.71"), nil
		}
	}}}
	link := &syscall.SockaddrLinklayer{Ifindex: 4, Pkttype: syscall.PACKET_HOST}
	first := captureOriginFrame("example.com", "192.168.1.71", "9.9.9.10", 1, testClientMAC)
	second := captureOriginFrame("example.com", "192.168.1.72", "9.9.9.10", 1, testClientMAC)
	if c.admitPacket(first, link, start) != "example.com" || calls != 1 {
		t.Fatal("initial trusted snapshot", calls)
	}
	for i := 1; i < 30; i++ {
		if c.admitPacket(first, link, start.Add(time.Duration(i)*time.Second)) != "example.com" || calls != 1 {
			t.Fatal("extra inventory reads", i, calls)
		}
	}
	if c.admitPacket(first, link, start.Add(30*time.Second)) != "" || c.origins.self != nil || calls != 2 {
		t.Fatal("stale snapshot used after refresh failure", calls)
	}
	if c.admitPacket(second, link, start.Add(59*time.Second)) != "" || calls != 2 {
		t.Fatal("failed inventory authorized next client", calls)
	}
	if c.admitPacket(first, link, start.Add(60*time.Second)) != "" || calls != 3 {
		t.Fatal("new router address not accounted for", calls)
	}
	if c.admitPacket(second, link, start.Add(61*time.Second)) != "example.com" || calls != 3 {
		t.Fatal("valid client not recovered", calls)
	}
}

func TestCaptureOriginMetadataAndVLAN(t *testing.T) {
	now := time.Unix(1000, 0)
	c := Capture{ifIndex: 4, origins: captureOriginGuard{load: func() (*captureSelfInventory, error) { return captureFixtureInventory("192.168.1.1", "fd00::1"), nil }}}
	frame := captureOriginFrame("example.com", "fd00::2", "2606:4700::1111", 65, testClientMAC)
	tagged := append(append(append([]byte{}, frame[:12]...), 0x81, 0, 0, 5), frame[12:]...)
	if c.admitPacket(tagged, &syscall.SockaddrLinklayer{Ifindex: 4, Pkttype: syscall.PACKET_HOST}, now) != "example.com" {
		t.Fatal("valid IPv6/HTTPS VLAN rejected")
	}
	for _, link := range []*syscall.SockaddrLinklayer{nil, {Ifindex: 5, Pkttype: syscall.PACKET_HOST}, {Ifindex: 4, Pkttype: 255}} {
		if c.admitPacket(tagged, link, now) != "" {
			t.Fatal("unverified packet metadata authorized", link)
		}
	}
}

func TestCaptureOriginAmbiguousMACBoundedRecheck(t *testing.T) {
	start := time.Unix(1000, 0)
	calls := 0
	c := Capture{ifIndex: 4, origins: captureOriginGuard{load: func() (*captureSelfInventory, error) {
		calls++
		if calls == 1 {
			return captureFixtureInventory("192.168.1.1"), nil
		}
		return captureFixtureInventory("192.168.1.1", "192.168.1.200"), nil
	}}}
	link := &syscall.SockaddrLinklayer{Ifindex: 4, Pkttype: syscall.PACKET_OUTGOING}
	foreign := captureOriginFrame("example.com", "192.168.1.71", "9.9.9.10", 1, testRouterMAC)
	newLocal := captureOriginFrame("example.com", "192.168.1.200", "9.9.9.10", 1, testRouterMAC)
	if c.admitPacket(foreign, link, start) != "example.com" || calls != 1 {
		t.Fatal("routed client with local MAC rejected", calls)
	}
	if c.admitPacket(foreign, link, start.Add(4*time.Second)) != "example.com" || calls != 1 {
		t.Fatal("too frequent recheck", calls)
	}
	if c.admitPacket(newLocal, link, start.Add(5*time.Second)) != "" || calls != 2 {
		t.Fatal("new local source not rechecked", calls)
	}
	for _, sec := range []int{6, 10, 20, 34} {
		if c.admitPacket(foreign, link, start.Add(time.Duration(sec)*time.Second)) != "example.com" || calls != 2 {
			t.Fatal("extra recheck or lost client", sec, calls)
		}
	}
	if c.admitPacket(foreign, link, start.Add(35*time.Second)) != "example.com" || calls != 3 {
		t.Fatal("routine refresh missing", calls)
	}
	for _, sec := range []int{39, 40, 59, 64} {
		if c.admitPacket(foreign, link, start.Add(time.Duration(sec)*time.Second)) != "example.com" || calls != 3 {
			t.Fatal("ambiguous recheck not rate limited", sec, calls)
		}
	}
}
