package main

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"syscall"
	"testing"

	"github.com/AdguardTeam/dnsproxy/upstream"
)

// TestNetworkLabResolver runs only inside the Linux test topology. Use its
// veth interface for DNS in place of the Keenetic point-to-point device.
func TestNetworkLabResolver(t *testing.T) {
	address := os.Getenv("VWARD_NETWORK_LAB_UPSTREAM")
	if address == "" {
		t.Skip("requires the isolated network lab")
	}
	dialer := &net.Dialer{Control: func(_, _ string, socket syscall.RawConn) error {
		var bindErr error
		if err := socket.Control(func(fd uintptr) {
			bindErr = syscall.SetsockoptString(int(fd), syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, "opkgtun7")
		}); err != nil {
			return err
		}
		return bindErr
	}}
	resolver := &tunnelUpstream{address: address, dial: dialer.DialContext}
	p, err := newProxy(netip.MustParseAddr("127.0.0.1"), 65154, []upstream.Upstream{resolver},
		[]string{"catalog.vpn.example", "learned.vpn.example", "protected.vpn.example"}, "catalog.vpn.example.")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	if err := p.Start(ctx); err != nil {
		t.Fatal(err)
	}
	fmt.Println("ready")
	<-ctx.Done()
	if err := p.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
}
