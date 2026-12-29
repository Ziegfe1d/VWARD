package main

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func TestOS52Compatibility(t *testing.T) {
	// Modeled from 5.2 guide command contexts; no actual 5.2 running-config available.
	for _, extra := range []string{"ip policy MyPolicy\n    dns-proxy\n        route object-group domain-list7 OpkgTun0 auto\n!\n", "ip policy MyPolicy\n    dns-proxy route object-group domain-list7 ISP auto reject\n!\n", "ip policy MyPolicy dns-proxy route object-group domain-list7 ISP auto\n!\n", "ip hotspot filter profile Safe object-group domain-list7\n!\n"} {
		f := fixture()
		f.extra = extra
		g := f.groups["domain-list7"]
		ctx := context.Background()
		m, e := readNativeLists(ctx, f.command)
		if e != nil || !m[g.ID].References || m[g.ID].Target != "OpkgTun0" {
			t.Fatalf("ref lost %s %v", extra, e)
		}
		for _, cmd := range [][]string{{"route", g.ID, "isp"}, {"delete", g.ID}} {
			f.commands = nil
			_, e := manageLists(ctx, f.command, "OpkgTun0", cmd)
			if e == nil || !slices.Equal(f.commands, []string{"show running-config"}) {
				t.Fatalf("unsafe scope mutation %v %v %v", cmd, e, f.commands)
			}
		}
		s, e := manageLists(ctx, f.command, "OpkgTun0", []string{"show", g.ID})
		if e != nil || (!strings.Contains(s, "политики") && !strings.Contains(s, "внешняя настройка")) {
			t.Fatalf("scope not shown %s %v", s, e)
		}
		s, e = manageLists(ctx, f.command, "OpkgTun0", []string{"add", g.ID, "added.example.org"})
		if e != nil || !strings.Contains(s, "Общая группа") || !slices.Contains(g.Includes, "added.example.org") {
			t.Fatalf("manual management lost %s %v", s, e)
		}
	}
	for _, raw := range []string{running[:len(running)-2] + " route rule 0 disable\n!\n", running[:len(running)-2] + " route rule 1 order 0\n!\n", strings.Replace(running, "AdaptiveAuto OpkgTun0 auto", "AdaptiveAuto OpkgTun0 auto disable", 1)} {
		r := parseRoutes(raw)
		if r.Err != nil || eligible(r, "new.example.com", "AdaptiveAuto", "OpkgTun0") {
			t.Fatalf("rule metadata not held %+v", r)
		}
		calls := []string{}
		call := func(_ context.Context, s string) (string, error) { calls = append(calls, s); return raw, nil }
		for _, cmd := range [][]string{{"route", "AdaptiveAuto", "isp"}, {"delete", "AdaptiveAuto"}, {"create", "newgroup", "Name", "vpn"}} {
			calls = nil
			_, e := manageLists(context.Background(), call, "OpkgTun0", cmd)
			if e == nil || !slices.Equal(calls, []string{"show running-config"}) {
				t.Fatalf("rule controls mutation %v %v", e, calls)
			}
		}
	}
}
