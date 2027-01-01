package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"time"

	"vward/internal/nativeobserve"
)

// A start-time check only. No polling, route modification or selected-WAN
// change. An unconfirmed legacy configuration is reported, not automatically
// stopped. A proven collision is different from absence of ownership proof.
type tunnelCheck struct {
	conflict, warning string
	checked           bool
}
func tunnelPrefix(f []string, host bool) (netip.Prefix, int) {
	return nativeobserve.TunnelPrefix(f, host)
}
func tunnelName(s string) string { return nativeobserve.TunnelName(s) }
func inspectNativeTunnel(raw string, c configuration, local []localInterface) tunnelCheck {
	var interfaces []nativeobserve.LocalInterface
	if len(local) > 0 {
		interfaces = make([]nativeobserve.LocalInterface, 0, len(local))
		for _, i := range local {
			interfaces = append(interfaces, nativeobserve.LocalInterface{Name: i.name, Prefixes: i.addresses})
		}
	}
	r := nativeobserve.InspectNativeTunnel(nativeobserve.TunnelInput{
		Raw: raw, NativeName: c.NativeTunnel, LocalName: c.Tunnel, Local: interfaces,
	})
	return tunnelCheck{conflict: r.Conflict, warning: r.Warning, checked: r.Checked}
}

func readTunnelCheck(c configuration) tunnelCheck {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	raw, e := nativeCommand(ctx, c.NDMC, "show running-config")
	if e != nil {
		return tunnelCheck{warning: "running-config не прочитан; конфликты не проверены"}
	}
	ifs, e := net.Interfaces()
	if e != nil {
		r := inspectNativeTunnel(raw, c, nil)
		if r.conflict == "" {
			r.checked = false
			if r.warning != "" {
				r.warning += "; "
			}
			r.warning += "адреса Linux не прочитаны; проверка неполна"
		}
		return r
	}
	local := make([]localInterface, 0, len(ifs))
	complete := true
	for _, i := range ifs {
		addrs, e := i.Addrs()
		if e != nil {
			complete = false
			continue
		}
		li := localInterface{name: i.Name, flags: i.Flags}
		for _, a := range addrs {
			if p, e := netip.ParsePrefix(a.String()); e == nil {
				li.addresses = append(li.addresses, p)
			} else {
				complete = false
			}
		}
		local = append(local, li)
	}
	r := inspectNativeTunnel(raw, c, local)
	if !complete && r.conflict == "" {
		r.checked = false
		if r.warning != "" {
			r.warning += "; "
		}
		r.warning += "локальные адреса Linux прочитаны не полностью"
	}
	return r
}
func tunnelCheckCLI(c configuration, args []string) error {
	if len(args) != 1 || args[0] != "check" {
		return errors.New("vward tunnel check")
	}
	r := readTunnelCheck(c)
	if r.conflict != "" {
		return errors.New("Конфликт туннеля: " + r.conflict)
	}
	if !r.checked {
		return errors.New("Проверка туннеля неполна: " + r.warning)
	}
	fmt.Println("В проверенных IPv4-настройках конфликтов не обнаружено. Приоритеты и маршруты клиентов не изменялись, фактический путь не измерен.")
	if r.warning != "" {
		fmt.Println("Предупреждение: " + r.warning + "; автоматических изменений нет.")
	}
	return nil
}
