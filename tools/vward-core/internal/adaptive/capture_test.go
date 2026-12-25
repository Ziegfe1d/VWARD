package adaptive

import (
	"net"
	"os"
	"syscall"
	"testing"
	"time"
)

// The kernel filter hands over a query sent to port 53, but a router-local
// sender on lo must never become automatic client-routing evidence.
func TestCaptureOnLoopback(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("a packet socket needs root")
	}
	c, err := OpenCapture("lo")
	if err != nil {
		t.Skipf("no packet socket here: %v", err)
	}
	defer c.Close()
	conn, err := net.Dial("udp4", "127.0.0.1:53")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	other, _ := net.Dial("udp4", "127.0.0.1:5353")
	defer other.Close()
	buf := make([]byte, 65536)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		other.Write(dnsQuery("mdns.example.com", 1, false))
		conn.Write(dnsQuery("captured.example.com", 1, false))
		n, sender, err := syscall.Recvfrom(c.fd, buf, 0)
		if err == syscall.EAGAIN || err == syscall.EINTR {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		name := queryName(buf[:n])
		if name == "mdns.example.com" {
			t.Fatal("port 5353 passed the filter")
		}
		if name == "captured.example.com" {
			link, ok := sender.(*syscall.SockaddrLinklayer)
			if !ok || link.Ifindex != c.ifIndex || !c.origins.refresh(time.Now()) {
				t.Fatal("kernel sender/inventory unverified")
			}
			if got := c.admitPacket(buf[:n], link, time.Now()); got != "" {
				t.Fatal("router self query became routing evidence", got)
			}
			return
		}
	}
	t.Fatal("the query was not captured")
}
