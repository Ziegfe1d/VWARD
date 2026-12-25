//go:build !vward_stock_route_lan

package main

import (
	"errors"
	"github.com/AdguardTeam/dnsproxy/proxy"
	"os"
)

func stockRouteNamespaceFront(l *frontLive, f *globalFilterController) (*proxy.Proxy, error) {
	if address := os.Getenv("VWARD_STOCK_ROUTE_FRONT_ADDR"); address != "" && address != "127.0.0.1" {
		return nil, errors.New("baseline test only supports loopback stock front")
	}
	return newFrontProxy(65155, l, f, "")
}
