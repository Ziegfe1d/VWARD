//go:build linux && vward_capture_namespace

package adaptive

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// This fixture runs only inside a new, empty router network namespace. A second
// namespace is connected to its real Linux bridge. It does not configure a DNS
// server, query the Internet or write any VWARD routing rules.
func TestCaptureOriginKernelNamespace(t *testing.T) {
	if os.Getenv("VWARD_CAPTURE_NS_TEST") != "1" {
		t.Skip("privileged namespace wrapper only")
	}
	parent := os.Getenv("VWARD_CAPTURE_PARENT_NS")
	here, err := os.Readlink("/proc/self/ns/net")
	if err != nil || parent == "" || here == parent || os.Geteuid() != 0 {
		t.Fatal("not disposable privileged router namespace", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	run := func(name string, args ...string) string {
		t.Helper()
		c, stop := context.WithTimeout(ctx, 3*time.Second)
		defer stop()
		out, e := exec.CommandContext(c, name, args...).CombinedOutput()
		if e != nil {
			t.Fatalf("%s %v: %s (%v)", name, args, out, e)
		}
		return string(out)
	}
	if o := run("ip", "-o", "link", "show"); strings.Count(strings.TrimSpace(o), "\n") != 0 || !strings.Contains(o, " lo:") {
		t.Fatal("namespace not empty", o)
	}
	// The holder exceeds the test's hard deadline; it cannot expire mid-test.
	child := exec.Command("unshare", "--net", "sleep", "45")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Process.Kill(); _ = child.Wait() })
	pid := strconv.Itoa(child.Process.Pid)
	var childNS string
	for i := 0; i < 100; i++ {
		childNS, _ = os.Readlink("/proc/" + pid + "/ns/net")
		if childNS != "" && childNS != here && childNS != parent {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if childNS == "" || childNS == here || childNS == parent {
		t.Fatal("unsafe client namespace")
	}
	cli := func(args ...string) string {
		t.Helper()
		actual, e := os.Readlink("/proc/" + pid + "/ns/net")
		if e != nil || actual != childNS {
			t.Fatal("client namespace gone", e)
		}
		return run("nsenter", append([]string{"-t", pid, "-n"}, args...)...)
	}
	const router4 = "192.0.2.1"
	const client4 = "192.0.2.2"
	const router6 = "fd00:53::1"
	const client6 = "fd00:53::2"
	const external4 = "198.51.100.53"
	const external6 = "2001:db8:53::53"
	const routerMAC = "02:00:00:00:53:01"
	const clientMAC = "02:00:00:00:53:02"
	run("ip", "link", "set", "lo", "up")
	run("ip", "link", "add", "br0", "type", "bridge")
	run("ip", "link", "add", "capture-port", "type", "veth", "peer", "name", "capture-peer")
	run("ip", "link", "set", "capture-peer", "netns", pid)
	run("ip", "link", "set", "capture-port", "master", "br0")
	run("ip", "link", "set", "br0", "address", routerMAC)
	run("ip", "link", "set", "capture-port", "up")
	run("ip", "link", "set", "br0", "up")
	run("ip", "addr", "add", router4+"/24", "dev", "br0")
	run("ip", "-6", "addr", "add", router6+"/64", "dev", "br0", "nodad")
	// External DNS destinations are documentation-only addresses on the isolated
	// router, never a public endpoint. The client must use the bridge next hop.
	run("ip", "addr", "add", external4+"/32", "dev", "lo")
	run("ip", "-6", "addr", "add", external6+"/128", "dev", "lo", "nodad")
	cli("ip", "link", "set", "lo", "up")
	cli("ip", "link", "set", "capture-peer", "address", clientMAC)
	cli("ip", "link", "set", "capture-peer", "up")
	cli("ip", "addr", "add", client4+"/24", "dev", "capture-peer")
	cli("ip", "-6", "addr", "add", client6+"/64", "dev", "capture-peer", "nodad")
	cli("ip", "route", "add", external4+"/32", "via", router4)
	cli("ip", "-6", "route", "add", external6+"/128", "via", router6)
	// Static isolated neighbors prevent ARP/NDP convergence from obscuring capture.
	for _, x := range []struct{ family, addr, mac string }{{"-4", client4, clientMAC}, {"-6", client6, clientMAC}} {
		run("ip", x.family, "neigh", "replace", x.addr, "lladdr", x.mac, "nud", "permanent", "dev", "br0")
	}
	for _, x := range []struct{ family, addr, mac string }{{"-4", router4, routerMAC}, {"-6", router6, routerMAC}} {
		cli("ip", x.family, "neigh", "replace", x.addr, "lladdr", x.mac, "nud", "permanent", "dev", "capture-peer")
	}
	cap, err := OpenCapture("br0")
	if err != nil {
		t.Fatal("actual AF_PACKET/BPF unavailable", err)
	}
	defer cap.Close()
	if !cap.OriginReady() {
		t.Fatal("actual kernel local-address inventory unverified")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct {
		name, src, dst, mac string
		qt                  uint16
		ptype               uint8
		own                 bool
	}{
		{"native4-a.example.com", client4, router4, clientMAC, 1, syscall.PACKET_HOST, false},
		{"native4-aaaa.example.com", client4, router4, clientMAC, 28, syscall.PACKET_HOST, false},
		{"native4-https.example.com", client4, router4, clientMAC, 65, syscall.PACKET_HOST, false},
		{"native6-a.example.com", client6, router6, clientMAC, 1, syscall.PACKET_HOST, false},
		{"native6-aaaa.example.com", client6, router6, clientMAC, 28, syscall.PACKET_HOST, false},
		{"native6-https.example.com", client6, router6, clientMAC, 65, syscall.PACKET_HOST, false},
		{"external4.example.com", client4, external4, clientMAC, 1, syscall.PACKET_HOST, false},
		{"external6.example.com", client6, external6, clientMAC, 65, syscall.PACKET_HOST, false},
		{"self4.example.com", router4, client4, routerMAC, 1, syscall.PACKET_OUTGOING, true},
		{"self6.example.com", router6, client6, routerMAC, 28, syscall.PACKET_OUTGOING, true},
	} {
		t.Run(x.name, func(t *testing.T) {
			if x.own {
				if e := sendCaptureKernelDNS(ctx, x.src, x.dst, x.name, x.qt); e != nil {
					t.Fatal(e)
				}
			} else {
				cli(exe, "-test.run=^TestCaptureKernelClient$", "-test.timeout=3s", "-test.v", "--", childNS, here, x.src, x.dst, x.name, strconv.Itoa(int(x.qt)))
			}
			// Observe the actual raw frame returned by the product socket and kernel
			// filter before invoking the same admission path as Capture.Next. Missing
			// frames (even own-source negatives) are failures, not successful denials.
			buf := make([]byte, 4096)
			n, sa, e := syscall.Recvfrom(cap.fd, buf, 0)
			if e != nil {
				t.Fatal("expected real bridge frame was not visible", e)
			}
			link, ok := sa.(*syscall.SockaddrLinklayer)
			if !ok {
				t.Fatalf("wrong kernel metadata %T", sa)
			}
			if n < 62 {
				t.Fatal("short Ethernet DNS frame", n)
			}
			// Verify the exact destination and complete DNS payload, including
			// qtype, rather than merely printing the intended send parameters.
			var actualDst netip.Addr
			var dnsOffset int
			if buf[12] == 8 && buf[13] == 0 {
				actualDst = netip.AddrFrom4([4]byte(buf[30:34]))
				dnsOffset = 14 + int(buf[14]&15)*4 + 8
			} else if buf[12] == 0x86 && buf[13] == 0xdd {
				actualDst = netip.AddrFrom16([16]byte(buf[38:54]))
				dnsOffset = 62
			} else {
				t.Fatal("unexpected Ethernet protocol")
			}
			wire := dnsQuery(x.name, x.qt, false)
			if actualDst != netip.MustParseAddr(x.dst) || dnsOffset > n || !bytes.Equal(buf[dnsOffset:n], wire) {
				t.Fatalf("actual destination/payload mismatch: %v offset=%d length=%d", actualDst, dnsOffset, n)
			}
			name, source := queryNameSource(buf[:n])
			mac := net.HardwareAddr(buf[6:12]).String()
			if name != x.name || source != netip.MustParseAddr(x.src) || link.Ifindex != cap.ifIndex || link.Pkttype != x.ptype || mac != x.mac {
				t.Fatalf("unexpected captured frame name=%q source=%v mac=%s interface=%d type=%d; expected %+v", name, source, mac, link.Ifindex, link.Pkttype, x)
			}
			got := cap.admitPacket(buf[:n], link, time.Now())
			want := x.name
			if x.own {
				want = ""
			}
			if got != want {
				t.Fatalf("actual capture admission=%q want=%q", got, want)
			}
			t.Logf("CAPTURE_KERNEL actual BPF frame source=%s dest=%s mac=%s ifindex=%d packettype=%d qtype=%d admitted=%v", source, x.dst, mac, link.Ifindex, link.Pkttype, x.qt, got != "")
		})
	}
}

func sendCaptureKernelDNS(ctx context.Context, src, dst, name string, qt uint16) error {
	d := net.Dialer{LocalAddr: &net.UDPAddr{IP: net.ParseIP(src)}, Timeout: time.Second}
	c, e := d.DialContext(ctx, "udp", net.JoinHostPort(dst, "53"))
	if e != nil {
		return e
	}
	defer c.Close()
	if e = c.SetWriteDeadline(time.Now().Add(time.Second)); e != nil {
		return e
	}
	p := dnsQuery(name, qt, false)
	n, e := c.Write(p)
	if e == nil && n != len(p) {
		return fmt.Errorf("short UDP send %d/%d", n, len(p))
	}
	return e
}

func TestCaptureKernelClient(t *testing.T) {
	// Only the parent fixture invokes this child, after verification of the
	// separate namespace. Sending to arbitrary addresses is never supported.
	args := os.Args
	for len(args) > 0 && args[0] != "--" {
		args = args[1:]
	}
	if len(args) == 0 {
		t.Skip("client child only")
	}
	if len(args) != 7 {
		t.Fatal("bad child arguments")
	}
	here, err := os.Readlink("/proc/self/ns/net")
	if err != nil || here != args[1] || here == args[2] || os.Geteuid() != 0 {
		t.Fatal("not isolated client", err)
	}
	if args[3] != "192.0.2.2" && args[3] != "fd00:53::2" {
		t.Fatal("unexpected source")
	}
	switch args[4] {
	case "192.0.2.1", "fd00:53::1", "198.51.100.53", "2001:db8:53::53":
	default:
		t.Fatal("unexpected destination")
	}
	qt, e := strconv.ParseUint(args[6], 10, 16)
	if e != nil || (qt != 1 && qt != 28 && qt != 65) || !strings.HasSuffix(args[5], ".example.com") {
		t.Fatal("unexpected query")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if e := sendCaptureKernelDNS(ctx, args[3], args[4], args[5], uint16(qt)); e != nil {
		t.Fatal(e)
	}
}
