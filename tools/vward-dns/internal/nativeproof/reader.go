package nativeproof

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"
)

type boundedOutput struct{ b bytes.Buffer }

func (w *boundedOutput) Write(p []byte) (int, error) {
	if len(p) > maxRead-w.b.Len() {
		return 0, errors.New("route observation exceeded its bound")
	}
	return w.b.Write(p)
}

func limitedRead(ctx context.Context, path string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 1750*time.Millisecond)
	defer cancel()
	var o boundedOutput
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = []string{"LC_ALL=C", "PATH=/opt/bin:/opt/sbin:/usr/sbin:/usr/bin:/sbin:/bin"}
	cmd.Stdout = &o
	cmd.Stderr = io.Discard
	cmd.WaitDelay = 150 * time.Millisecond
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return o.b.String(), nil
}

// ReadBusyBox runs four bounded, non-mutating reads of one dedicated table and
// the small rule census. The caller must supply the trusted local executable;
// there is no PATH fallback, route-get/test, or full route-table scan. This
// method performs no scheduled reads and success is only a shape observation.
func ReadBusyBox(ctx context.Context, path string, scope Scope) Observation {
	no := func(s string) Observation { return Observation{Reason: s} }
	if !scope.valid() {
		return no("scope_unverified")
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return no("observer_unavailable")
	}
	var applet []string
	switch filepath.Base(path) {
	case "busybox":
		applet = []string{"ip"}
	case "ip":
	default:
		return no("observer_unavailable")
	}
	family := "inet6"
	if scope.Source.Is4() {
		family = "inet"
	}
	table := strconv.FormatUint(uint64(scope.Table), 10)
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	read := func(args ...string) (string, error) {
		all := append([]string{}, applet...)
		all = append(all, "-f", family, "-o")
		return limitedRead(ctx, path, append(all, args...)...)
	}
	var one, two Snapshot
	for _, s := range []*Snapshot{&one, &two} {
		var err error
		s.Rules, err = read("rule", "list")
		if err != nil {
			return no("rules_unavailable")
		}
		s.Routes, err = read("route", "list", "table", table)
		if err != nil {
			return no("routes_unavailable")
		}
	}
	return Assess(scope, one, two)
}
