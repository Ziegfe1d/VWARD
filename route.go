package main

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strings"
	"time"
)

type routeSnapshot struct {
	Groups     map[string][]string
	Excludes   map[string][]string
	Count      map[string]int
	References map[string]bool
	Target     map[string]string
	Err        error
}

func parseRoutes(config string) routeSnapshot {
	r := routeSnapshot{Groups: map[string][]string{}, Excludes: map[string][]string{}, Count: map[string]int{}, Target: map[string]string{}, References: map[string]bool{}}
	lists, e := parseNativeLists(config)
	if e != nil {
		r.Err = e
		return r
	}
	for k, g := range lists {
		r.Groups[k] = g.Includes
		r.Excludes[k] = g.Excludes
		r.Count[k] = len(g.Includes) + len(g.Excludes)
		r.Target[k] = g.Target
		r.References[k] = g.References || g.RouteControls
	}
	return r
}
func validHost(h string) bool {
	return strings.IndexByte(h, '.') >= 0 && validDNSLabels(h)
}

// Validate ASCII DNS labels without allocating a temporary slice of labels.
// The caller retains its existing normalization and single-label policy.
func validDNSLabels(h string) bool {
	if len(h) == 0 || len(h) > 253 {
		return false
	}
	start := 0
	for i := 0; i < len(h); i++ {
		c := h[i]
		if c == '.' {
			if i == start || i-start > 63 || h[start] == '-' || h[i-1] == '-' {
				return false
			}
			start = i + 1
			continue
		}
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return start < len(h) && len(h)-start <= 63 && h[start] != '-' && h[len(h)-1] != '-'
}
func covers(d, s string) bool { return d == s || strings.HasSuffix(d, "."+s) }
func eligible(r routeSnapshot, d, auto, tun string) bool {
	d = strings.TrimSuffix(strings.ToLower(d), ".")
	if r.Err != nil || !validHost(d) || covers(d, "ru") || covers(d, "xn--p1ai") || covers(d, "local") || covers(d, "lan") || covers(d, "localhost") {
		return false
	}
	if _, ok := r.Groups[auto]; !ok || !strings.EqualFold(r.Target[auto], tun) || len(r.Groups[auto]) >= nativeListLimit || r.Count[auto] >= nativeListLimit || r.References[auto] {
		return false
	}
	for g, ss := range r.Groups {
		if r.Target[g] == "" && !r.References[g] {
			continue
		}
		for _, entries := range [][]string{ss, r.Excludes[g]} {
			for _, s := range entries {
				if covers(d, s) || covers(s, d) {
					return false
				}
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

// A generous capture limit, separate from the firmware's configuration
// capacity. Never accept a truncated native response as authoritative.
const nativeOutputLimit = 2 * 1024 * 1024

type nativeOutput struct {
	buf      bytes.Buffer
	cancel   context.CancelFunc
	overflow bool
}

func (w *nativeOutput) Write(p []byte) (int, error) {
	if len(p) > nativeOutputLimit-w.buf.Len() {
		w.overflow = true
		w.cancel()
		return 0, errors.New("native output limit")
	}
	// bytes.Buffer may double a non-power-of-two backing allocation past
	// the logical limit. Grow explicitly, preserving small-response memory
	// usage and bounding even adversarially irregular pipe chunks.
	need := w.buf.Len() + len(p)
	if need > w.buf.Cap() {
		next := max(64, w.buf.Cap())
		for next < need {
			next *= 2
		}
		next = min(next, nativeOutputLimit)
		b := bytes.NewBuffer(make([]byte, 0, next))
		_, _ = b.Write(w.buf.Bytes())
		w.buf = *b
	}
	return w.buf.Write(p)
}
func nativeCommand(ctx context.Context, ndmc, cmd string) (string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	command := exec.CommandContext(ctx, ndmc, "-c", cmd)
	// Bound pipe draining even if a subprocess inherits ndmc’s stdout/stderr.
	command.WaitDelay = 100 * time.Millisecond
	output := nativeOutput{cancel: cancel}
	// os/exec serializes writes when Stdout and Stderr share the same writer.
	command.Stdout = &output
	command.Stderr = &output
	e := command.Run()
	if output.overflow {
		return "", errors.New("ответ ndmc превысил безопасный размер; результат не подтверждён")
	}
	s := output.buf.String()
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
