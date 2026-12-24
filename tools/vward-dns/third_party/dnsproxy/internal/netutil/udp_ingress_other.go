//go:build unix && !linux

package netutil

import "net/netip"

func udpIngressIndex(_ []byte, _ int, _ netip.Addr) int { return 0 }
