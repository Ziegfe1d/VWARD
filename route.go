package main

import (
	"bufio"
	"context"
	"errors"
	"os/exec"
	"strings"
)

type routeSnapshot struct {
	Groups map[string][]string
	Target map[string]string
	Err    error
}

func parseRoutes(config string) routeSnapshot {
	r := routeSnapshot{Groups: map[string][]string{}, Target: map[string]string{}}
	group := ""
	dns := false
	s := bufio.NewScanner(strings.NewReader(config))
	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		if f[0] == "!" {
			group = ""
			dns = false
			continue
		}
		if len(f) == 3 && f[0] == "object-group" && f[1] == "fqdn" {
			group = f[2]
			if _, ok := r.Groups[group]; ok {
				r.Err = errors.New("повтор FQDN-группы в конфигурации")
				return r
			}
			r.Groups[group] = nil
			dns = false
			continue
		}
		if len(f) == 1 && f[0] == "dns-proxy" {
			group = ""
			dns = true
			continue
		}
		if group != "" && f[0] == "include" && len(f) == 2 {
			r.Groups[group] = append(r.Groups[group], strings.TrimSuffix(strings.ToLower(f[1]), "."))
			continue
		}
		if dns && len(f) >= 4 && f[0] == "route" && f[1] == "object-group" {
			if _, ok := r.Target[f[2]]; ok {
				r.Err = errors.New("повтор FQDN-маршрута в конфигурации")
				return r
			}
			r.Target[f[2]] = f[3]
		}
	}
	if e := s.Err(); e != nil {
		r.Err = e
	}
	return r
}
func validHost(h string) bool {
	if len(h) > 253 || !strings.Contains(h, ".") {
		return false
	}
	for _, l := range strings.Split(h, ".") {
		if len(l) == 0 || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return false
		}
		for _, c := range l {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}
func covers(d, s string) bool { return d == s || strings.HasSuffix(d, "."+s) }
func eligible(r routeSnapshot, d, auto, tun string) bool {
	d = strings.TrimSuffix(strings.ToLower(d), ".")
	if r.Err != nil || !validHost(d) || covers(d, "ru") || covers(d, "xn--p1ai") || covers(d, "local") || covers(d, "lan") || covers(d, "localhost") {
		return false
	}
	if _, ok := r.Groups[auto]; !ok || !strings.EqualFold(r.Target[auto], tun) {
		return false
	}
	for g, ss := range r.Groups {
		if r.Target[g] == "" {
			continue
		}
		for _, s := range ss {
			// Avoid an automatically added ancestor of any explicitly routed child.
			if covers(d, s) || covers(s, d) {
				return false
			}
		}
	}
	return true
}
func safeGroup(g string) bool {
	if len(g) == 0 || len(g) > 64 {
		return false
	}
	for _, c := range g {
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}
func nativeCommand(ctx context.Context, ndmc, cmd string) (string, error) {
	b, e := exec.CommandContext(ctx, ndmc, "-c", cmd).CombinedOutput()
	s := string(b)
	lower := strings.ToLower(s)
	if e != nil || strings.Contains(lower, "error:") || strings.Contains(lower, "error[") || strings.Contains(lower, "core::configurator: not found") {
		return "", errors.New("ошибка ndmc")
	}
	return s, nil
}
func nativeRoutes(ctx context.Context, ndmc string) (routeSnapshot, error) {
	s, e := nativeCommand(ctx, ndmc, "show running-config")
	if e != nil {
		return routeSnapshot{}, e
	}
	r := parseRoutes(s)
	if r.Err != nil {
		return routeSnapshot{}, r.Err
	}
	return r, nil
}
func appendDomain(ctx context.Context, ndmc, g, tun, d string) (bool, error) {
	d = strings.TrimSuffix(strings.ToLower(d), ".")
	r, e := nativeRoutes(ctx, ndmc)
	if e != nil {
		return false, e
	}
	if !safeGroup(g) || !eligible(r, d, g, tun) {
		return false, nil
	}
	if _, e = nativeCommand(ctx, ndmc, "object-group fqdn "+g+" include "+d); e != nil {
		return false, e
	}
	r, e = nativeRoutes(ctx, ndmc)
	if e != nil {
		return false, e
	}
	verified := false
	if strings.EqualFold(r.Target[g], tun) {
		for _, member := range r.Groups[g] {
			if member == d {
				verified = true
				break
			}
		}
	}
	if !verified {
		return false, errors.New("добавление FQDN не подтверждено")
	}
	_, e = nativeCommand(ctx, ndmc, "system configuration save")
	return e == nil, e
}
func shouldAdd(isp, vpn bool) bool { return !isp && vpn }
