package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"
)

// Read-only evidence, never authority to install/delete IPv6 routes. Keenetic
// OS 5.2 reference KN-1913 §§3.37.134, 3.85.4, 3.103, 3.184.82. The IPv4
// category ownership journal cannot claim IPv6. No traffic probes are sent.
// A positive observation is not proof of the marked path of a LAN client.
type ipv6ConfigEvidence struct {
	tunDefined                                                     bool
	tunAddress, globalRoutes, policyRoutes, ownRoutes, otherRoutes int
}
type ipv6RouteEvidence struct{ total, defaultRoutes, ownRoutes, otherRoutes, rejectRoutes int }

func ipv6DiagnosticText(raw string) (string, error) {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.TrimSuffix(strings.TrimRight(raw, "\n"), "\n\x1b[K")
	if strings.ContainsAny(raw, "\x00\r\x1b") || len(raw) > nativeOutputLimit || strings.TrimSpace(raw) == "" {
		return "", errors.New("неподтверждённый ответ IPv6")
	}
	return raw, nil
}
func ipv6Addr(addr string) bool {
	a, e := netip.ParseAddr(addr)
	return e == nil && a.Is6() && !a.Is4In6() && a.Zone() == ""
}
func ipv6Prefix(p string) (netip.Prefix, bool) {
	v, e := netip.ParsePrefix(p)
	return v, e == nil && v.Addr().Is6() && !v.Addr().Is4In6() && v == v.Masked()
}

func inspectIPv6Config(raw, tun string) (ipv6ConfigEvidence, error) {
	var result ipv6ConfigEvidence
	fail := func() (ipv6ConfigEvidence, error) {
		return ipv6ConfigEvidence{}, errors.New("неподтверждённый running-config IPv6")
	}
	raw, e := ipv6DiagnosticText(raw)
	if e != nil || !safeGroup(tun) || !strings.HasSuffix(strings.TrimRight(raw, "\n"), "\n!") {
		return fail()
	}
	if _, e = parseNativeLists(raw); e != nil {
		return fail()
	}
	// Count only explicitly observed commands, not inherited/native routing
	// policy, aliases or kernel-provided routes. Unknown targets are 'other'.
	own, policy := false, false
	for _, line := range strings.Split(raw, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		top := line[0] != ' ' && line[0] != '\t'
		if f[0] == "!" {
			if top {
				own, policy = false, false
			}
			continue
		}
		args := f
		if top {
			own, policy = false, false
			if f[0] == "interface" && len(f) >= 2 && strings.EqualFold(tunnelName(f[1]), tun) {
				if len(f) != 2 || result.tunDefined {
					return fail()
				}
				result.tunDefined = true
				own = true
			}
			if len(f) >= 3 && f[0] == "ip" && f[1] == "policy" {
				policy = true
				args = f[3:]
			}
		}
		if own && len(args) >= 2 && args[0] == "ipv6" && args[1] == "address" {
			if len(args) != 3 {
				return fail()
			}
			p, er := netip.ParsePrefix(args[2])
			if args[2] != "auto" && !ipv6Addr(args[2]) && (er != nil || !p.Addr().Is6() || p.Addr().Is4In6()) {
				return fail()
			}
			result.tunAddress++
		}
		if len(args) >= 2 && args[0] == "ipv6" && args[1] == "route" {
			if len(args) < 4 || (!top && !policy) {
				return fail()
			}
			if _, ok := ipv6Prefix(args[2]); !ok && args[2] != "default" {
				return fail()
			}
			if args[2] == "default" && policy {
				return fail()
			}
			// Validate the observed route argument shape without generating a
			// native mutation. The global reference has an auto/reject example;
			// recognise it for counting only, never infer fail-closed semantics.
			if !ipv6Addr(args[3]) && !knownNativeInterface(tunnelName(args[3])) {
				return fail()
			}
			j := 4
			if !ipv6Addr(args[3]) && j < len(args) && ipv6Addr(args[j]) {
				j++
			}
			if j < len(args) && args[j] == "auto" {
				j++
			}
			if j < len(args) {
				if _, err := strconv.ParseUint(args[j], 10, 32); err == nil {
					j++
				}
			}
			if j < len(args) && args[j] == "reject" {
				j++
			}
			if j != len(args) {
				return fail()
			}
			if policy {
				result.policyRoutes++
			} else {
				result.globalRoutes++
			}
			if strings.EqualFold(tunnelName(args[3]), tun) {
				result.ownRoutes++
			} else {
				result.otherRoutes++
			}
		}
	}
	return result, nil
}

// Native CLI describes one route6 record as a destination, gateway, interface,
// metric, flags, rejecting, proto, floating and static fields. Unknown shape
// is not interpreted as an empty routing table. We publish counts, not values.
func inspectIPv6Routes(raw, tun string) (ipv6RouteEvidence, error) {
	var result ipv6RouteEvidence
	fail := func() (ipv6RouteEvidence, error) {
		return ipv6RouteEvidence{}, errors.New("неподтверждённая таблица IPv6")
	}
	raw, e := ipv6DiagnosticText(raw)
	if e != nil || !safeGroup(tun) {
		return fail()
	}
	var fields map[string]string
	keys := []string{"destination", "gateway", "interface", "metric", "flags", "rejecting", "proto", "floating", "static"}
	flush := func() bool {
		if fields == nil {
			return true
		}
		if len(fields) != len(keys) {
			return false
		}
		p, ok := ipv6Prefix(fields["destination"])
		if !ok || !ipv6Addr(fields["gateway"]) {
			return false
		}
		if _, e := strconv.ParseUint(fields["metric"], 10, 32); e != nil || fields["flags"] == "" || fields["proto"] == "" {
			return false
		}
		if fields["rejecting"] != "no" && fields["rejecting"] != "yes" {
			return false
		}
		for _, k := range []string{"floating", "static"} {
			if fields[k] != "no" && fields[k] != "yes" {
				return false
			}
		}
		if fields["interface"] == "" && fields["rejecting"] != "yes" {
			return false
		}
		result.total++
		if p.Bits() == 0 {
			result.defaultRoutes++
		}
		if strings.EqualFold(tunnelName(fields["interface"]), tun) {
			result.ownRoutes++
		} else {
			result.otherRoutes++
		}
		if fields["rejecting"] == "yes" {
			result.rejectRoutes++
		}
		return true
	}
	for _, line := range strings.Split(raw, "\n") {
		s := strings.TrimSpace(line)
		if s == "" {
			continue
		}
		if s == "route6:" {
			if !flush() {
				return fail()
			}
			fields = map[string]string{}
			continue
		}
		k, v, ok := strings.Cut(s, ":")
		if !ok || fields == nil {
			return fail()
		}
		known := false
		for _, key := range keys {
			if k == key {
				known = true
				break
			}
		}
		if _, dup := fields[k]; dup || !known {
			return fail()
		}
		fields[k] = strings.TrimSpace(v)
	}
	if !flush() || result.total == 0 {
		return fail()
	}
	return result, nil
}

func ipv6LocalInterface(name string) (localInterface, error) {
	i, e := net.InterfaceByName(name)
	if e != nil {
		return localInterface{}, e
	}
	out := localInterface{name: i.Name, flags: i.Flags}
	aa, e := i.Addrs()
	if e != nil {
		return out, e
	}
	for _, a := range aa {
		p, e := netip.ParsePrefix(a.String())
		if e != nil {
			return localInterface{}, errors.New("неподтверждённые адреса Linux")
		}
		out.addresses = append(out.addresses, p)
	}
	return out, nil
}

func reportIPv6Check(ctx context.Context, w io.Writer, c configuration, call ndmCall, local func(string) (localInterface, error)) error {
	fmt.Fprintln(w, "IPv6: диагностические наблюдения; адреса не выводятся. Записей и сетевых проб нет.")
	if raw, e := call(ctx, "show running-config"); e == nil {
		if x, e := inspectIPv6Config(raw, c.NativeTunnel); e == nil {
			fmt.Fprintf(w, "native=confirmed tun_defined=%t tun_address_commands=%d global_routes=%d policy_routes=%d tun_routes=%d other_routes=%d\n", x.tunDefined, x.tunAddress, x.globalRoutes, x.policyRoutes, x.ownRoutes, x.otherRoutes)
		} else {
			fmt.Fprintln(w, "native=unknown")
		}
	} else {
		fmt.Fprintln(w, "native=unknown")
	}
	if raw, e := call(ctx, "show ipv6 route"); e == nil {
		if x, e := inspectIPv6Routes(raw, c.NativeTunnel); e == nil {
			fmt.Fprintf(w, "runtime=confirmed observed_routes=%d default_routes=%d tun_routes=%d other_routes=%d rejecting_routes=%d\n", x.total, x.defaultRoutes, x.ownRoutes, x.otherRoutes, x.rejectRoutes)
		} else {
			fmt.Fprintln(w, "runtime=unknown")
		}
	} else {
		fmt.Fprintln(w, "runtime=unknown")
	}
	for _, x := range []struct{ label, name string }{{"tun", c.Tunnel}, {"lan", c.LAN}} {
		i, e := local(x.name)
		if e != nil || i.name != x.name || x.name == "" {
			fmt.Fprintf(w, "linux_%s=unknown\n", x.label)
			continue
		}
		nonlink, link := 0, 0
		for _, p := range i.addresses {
			if a := p.Addr(); a.Is6() && !a.Is4In6() {
				if a.IsLinkLocalUnicast() {
					link++
				} else if a.IsGlobalUnicast() {
					nonlink++
				}
			}
		}
		fmt.Fprintf(w, "linux_%s=confirmed %s_up=%t %s_nonlink=%d %s_linklocal=%d\n", x.label, x.label, i.flags&net.FlagUp != 0, x.label, nonlink, x.label, link)
	}
	return errors.New("IPv6 HOLD: управление IP-категориями выключено; путь клиента через VPN и владение IPv6-маршрутами не подтверждены. Настройки не изменялись")
}
func ipv6CheckCLI(c configuration) error {
	ctx, stop := context.WithTimeout(context.Background(), 12*time.Second)
	defer stop()
	return reportIPv6Check(ctx, os.Stdout, c, func(ctx context.Context, cmd string) (string, error) { return nativeCommand(ctx, c.NDMC, cmd) }, ipv6LocalInterface)
}
