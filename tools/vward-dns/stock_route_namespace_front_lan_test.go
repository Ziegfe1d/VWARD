//go:build vward_stock_route_lan

package main

import (
	"errors"
	"github.com/AdguardTeam/dnsproxy/proxy"
	"net/netip"
	"os"
)

// Test-only adapter for the candidate. This tag is not supported on C19.
func stockRouteNamespaceFront(l *frontLive, f *globalFilterController) (*proxy.Proxy, error) {
	switch address := os.Getenv("VWARD_STOCK_ROUTE_FRONT_ADDR"); address {
	case "", "127.0.0.1":
		return newFrontProxy(65155, l, f, "")
	case "192.168.90.1":
		return newFrontProxyAt(netip.MustParseAddr(address), "lan0", 65155, l, f, "")
	default:
		return nil, errors.New("invalid isolated stock front test address")
	}
}
