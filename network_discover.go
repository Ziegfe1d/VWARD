package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"
)

// Setup uses only the IPv4 state actually exposed by the native router and
// kernel. No route changes, remote probe, interface-name or model guesses.
type localInterface struct {
	name      string
	flags     net.Flags
	addresses []netip.Prefix
}
type nativeInterface struct {
	id, name, kind, state, link, security, global, address, mask string
}

func parseNativeInterfaces(raw string) ([]nativeInterface, error) {
	var out []nativeInterface
	var cur *nativeInterface
	seen := map[string]bool{}
	flush := func() error {
		if cur == nil {
			return nil
		}
		if cur.id == "" || cur.name == "" || cur.kind == "" || seen[cur.id] {
			return errors.New("неполный список интерфейсов Keenetic")
		}
		seen[cur.id] = true
		out = append(out, *cur)
		return nil
	}
	var fields map[string]bool
	depth := -1
	for _, line := range strings.Split(raw, "\n") {
		s := strings.TrimSpace(line)
		if strings.HasPrefix(s, "Interface, name = ") {
			if e := flush(); e != nil {
				return nil, e
			}
			cur = &nativeInterface{}
			fields = map[string]bool{}
			depth = -1
			continue
		}
		if cur == nil {
			continue
		}
		k, v, ok := strings.Cut(s, ":")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		if depth < 0 && k == "id" {
			depth = indent
		}
		if depth < 0 || depth != indent {
			continue
		}
		var p *string
		switch k {
		case "id":
			p = &cur.id
		case "interface-name":
			p = &cur.name
		case "type":
			p = &cur.kind
		case "state":
			p = &cur.state
		case "link":
			p = &cur.link
		case "security-level":
			p = &cur.security
		case "global":
			p = &cur.global
		case "address":
			p = &cur.address
		case "mask":
			p = &cur.mask
		}
		if p != nil {
			// A nested section may also use address/type fields. Never interpret
			// duplicate scalar fields as trustworthy top-level interface evidence.
			if fields[k] {
				return nil, errors.New("неоднозначные поля интерфейса Keenetic")
			}
			fields[k] = true
			*p = v
		}
	}
	if e := flush(); e != nil {
		return nil, e
	}
	if len(out) == 0 {
		return nil, errors.New("нативные интерфейсы не прочитаны")
	}
	return out, nil
}
func nativeIPv4(n nativeInterface) (netip.Prefix, bool) {
	a, e := netip.ParseAddr(n.address)
	if e != nil || !a.Is4() || !a.IsGlobalUnicast() || a.IsLinkLocalUnicast() {
		return netip.Prefix{}, false
	}
	m := net.ParseIP(n.mask).To4()
	if m == nil {
		return netip.Prefix{}, false
	}
	bits, total := net.IPMask(m).Size()
	if total != 32 || bits == 0 {
		return netip.Prefix{}, false
	}
	return netip.PrefixFrom(a, bits), true
}
func uniqueLocal(p netip.Prefix, ifs []localInterface) (string, error) {
	name := ""
	for _, i := range ifs {
		if i.flags&net.FlagUp == 0 || i.flags&net.FlagLoopback != 0 {
			continue
		}
		for _, a := range i.addresses {
			if a == p {
				if name != "" {
					return "", errors.New("неоднозначный адрес интерфейса Linux")
				}
				name = i.name
			}
		}
	}
	if name == "" {
		return "", errors.New("адрес Keenetic не подтверждён Linux")
	}
	return name, nil
}
func defaultIPv4Interface(raw string) (string, error) {
	s := bufio.NewScanner(strings.NewReader(raw))
	if !s.Scan() || !strings.HasPrefix(s.Text(), "Iface") {
		return "", errors.New("таблица маршрутов не прочитана")
	}
	selected := ""
	var best uint64
	tie := false
	for s.Scan() {
		f := strings.Fields(s.Text())
		if len(f) == 0 {
			continue
		}
		if len(f) < 11 {
			return "", errors.New("неполная таблица маршрутов")
		}
		if f[1] != "00000000" || f[7] != "00000000" {
			continue
		}
		flags, e := strconv.ParseUint(f[3], 16, 32)
		if e != nil {
			return "", errors.New("неверные флаги маршрута")
		}
		if flags&1 == 0 || flags&0x200 != 0 {
			continue
		}
		metric, e := strconv.ParseUint(f[6], 10, 32)
		if e != nil {
			return "", errors.New("неверная метрика маршрута")
		}
		if selected == "" || metric < best {
			selected, best, tie = f[0], metric, false
		} else if metric == best && f[0] != selected {
			tie = true
		}
	}
	if s.Err() != nil || selected == "" || tie {
		return "", errors.New("нет однозначного активного IPv4-маршрута по умолчанию")
	}
	return selected, nil
}
func providerKind(k string) bool {
	switch strings.ToLower(k) {
	case "gigabitethernet", "fastethernet", "ethernet", "vlan", "pppoe", "usblte", "usbmodem", "lte", "wifistation":
		return true
	}
	return false
}
func selectFreshLAN(raw string, local []localInterface) (lan, dns string, err error) {
	native, e := parseNativeInterfaces(raw)
	if e != nil {
		return "", "", e
	}
	count := 0
	for _, n := range native {
		if n.name != "Home" {
			continue
		}
		count++
		p, ok := nativeIPv4(n)
		if n.kind != "Bridge" || n.state != "up" || n.link != "up" || n.security != "private" || !ok {
			return "", "", errors.New("Home не подтверждён как активный частный IPv4-сегмент")
		}
		lan, e = uniqueLocal(p, local)
		if e != nil {
			return "", "", e
		}
		dns = p.Addr().String()
	}
	if count != 1 {
		return "", "", errors.New("Home не определён однозначно")
	}
	return
}
func selectFreshNetwork(raw, routes string, local []localInterface) (wan, lan, dns string, err error) {
	native, e := parseNativeInterfaces(raw)
	if e != nil {
		return "", "", "", e
	}
	wan, e = defaultIPv4Interface(routes)
	if e != nil {
		return "", "", "", e
	}
	homeCount, providerCount := 0, 0
	for _, n := range native {
		if n.name == "Home" {
			homeCount++
			p, ok := nativeIPv4(n)
			if n.kind != "Bridge" || n.state != "up" || n.link != "up" || n.security != "private" || !ok {
				return "", "", "", errors.New("Home не подтверждён как активный частный IPv4-сегмент")
			}
			lan, e = uniqueLocal(p, local)
			if e != nil {
				return "", "", "", e
			}
			dns = p.Addr().String()
		}
		p, ok := nativeIPv4(n)
		if !ok {
			continue
		}
		// Match by actual address and prefix, avoiding native aliases as Linux names.
		for _, i := range local {
			if i.name != wan || i.flags&net.FlagUp == 0 || i.flags&net.FlagLoopback != 0 {
				continue
			}
			for _, a := range i.addresses {
				if a == p {
					if n.security != "public" || n.global != "yes" || n.state != "up" || n.link != "up" || !providerKind(n.kind) {
						return "", "", "", errors.New("маршрут по умолчанию не подтверждён как интерфейс провайдера")
					}
					matched, e := uniqueLocal(p, local)
					if e != nil || matched != wan {
						return "", "", "", errors.New("адрес WAN неоднозначен")
					}
					providerCount++
				}
			}
		}
	}
	if homeCount != 1 || providerCount != 1 || wan == lan {
		return "", "", "", errors.New("WAN/Home не определены однозначно")
	}
	return wan, lan, dns, nil
}
func discoverFreshNetwork(c *configuration) error {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	raw, e := nativeCommand(ctx, c.NDMC, "show interface")
	if e != nil {
		return e
	}
	ifs, e := net.Interfaces()
	if e != nil {
		return e
	}
	local := make([]localInterface, 0, len(ifs))
	for _, i := range ifs {
		a, e := i.Addrs()
		if e != nil {
			return fmt.Errorf("адреса Linux: %w", e)
		}
		li := localInterface{name: i.Name, flags: i.Flags}
		for _, x := range a {
			if p, e := netip.ParsePrefix(x.String()); e == nil {
				li.addresses = append(li.addresses, p)
			}
		}
		local = append(local, li)
	}
	if !c.hasVPN() {
		lan, dns, e := selectFreshLAN(raw, local)
		if e != nil {
			return e
		}
		c.WAN = ""
		c.LAN, c.RouterDNS = lan, dns
		return nil
	}
	routes, e := os.ReadFile("/proc/net/route")
	if e != nil {
		return e
	}
	wan, lan, dns, e := selectFreshNetwork(raw, string(routes), local)
	if e != nil {
		return e
	}
	c.WAN, c.LAN, c.RouterDNS = wan, lan, dns
	return nil
}
