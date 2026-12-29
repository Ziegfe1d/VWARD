package main

import (
	"context"
	"fmt"
	"slices"
	"testing"
)

func TestOfflineCreateCollisionHolds(t *testing.T) {
	f := fixture()
	call := func(ctx context.Context, s string) (string, error) {
		if s == "object-group fqdn Fresh" {
			f.groups["Fresh"] = &fqdnList{ID: "Fresh", Description: "External", Includes: []string{"external.example.net"}, RouteArgs: "ISP auto", Target: "ISP"}
		}
		return f.command(ctx, s)
	}
	_, e := manageLists(context.Background(), call, "OpkgTun0", []string{"create", "Fresh", "My list", "vpn"})
	g := f.groups["Fresh"]
	if e == nil || g.Description != "External" || g.RouteArgs != "ISP auto" || !slices.Equal(g.Includes, []string{"external.example.net"}) {
		t.Fatal("external list overwritten", e, f.commands)
	}
}
func TestOfflineManualMoveLostAck(t *testing.T) {
	for _, kind := range []string{"lost-ack", "lost-read", "unreadable", "changed-policy", "changed-source"} {
		t.Run(kind, func(t *testing.T) {
			f := fixture()
			src := f.groups["domain-list7"]
			target := f.groups["System"]
			d := "old.example.net"
			failRead := 0
			call := func(ctx context.Context, s string) (string, error) {
				if s == "show running-config" && failRead > 0 {
					failRead--
					return "", fmt.Errorf("read failed")
				}
				r, e := f.command(ctx, s)
				if s == "no object-group fqdn domain-list7 include "+d {
					target.Includes = without(target.Includes, d)
					switch kind {
					case "lost-ack":
						return "", fmt.Errorf("ack lost")
					case "lost-read":
						failRead = 1
					case "unreadable":
						failRead = 10
					case "changed-policy":
						f.extra = "ip policy User\n    dns-proxy route object-group System ISP auto\n!\n"
					case "changed-source":
						src.Excludes = append(src.Excludes, "example.net")
					}
				}
				return r, e
			}
			_, e := manageLists(context.Background(), call, "OpkgTun0", []string{"move", src.ID, target.ID, d})
			if e == nil {
				t.Fatal("unconfirmed move succeeded")
			}
			restored := slices.Contains(src.Includes, d)
			if restored != (kind == "lost-ack" || kind == "lost-read") {
				t.Fatalf("restore=%v kind=%s commands=%v", restored, kind, f.commands)
			}
			if slices.Contains(f.commands, "system configuration save") {
				t.Fatal("failed transfer saved")
			}
		})
	}
}
func TestOfflineFullEditExternalChangeHolds(t *testing.T) {
	f := fixture()
	g := f.groups["domain-list7"]
	g.Includes = nil
	g.Excludes = nil
	for i := 0; i < 300; i++ {
		g.Includes = append(g.Includes, fmt.Sprintf("d%d.example.net", i))
	}
	call := func(ctx context.Context, s string) (string, error) {
		r, e := f.command(ctx, s)
		if s == "no object-group fqdn domain-list7 include d0.example.net" {
			g.RouteArgs = "ISP auto"
			g.Target = "ISP"
		}
		return r, e
	}
	_, e := manageLists(context.Background(), call, "OpkgTun0", []string{"edit", g.ID, "d0.example.net", "new.example.org"})
	if e == nil || slices.Contains(g.Includes, "new.example.org") || slices.Contains(f.commands, "system configuration save") {
		t.Fatal("edited external changed group", e, f.commands)
	}
}

func TestOfflineCreateChangedAfterLabelHolds(t *testing.T) {
	f := fixture()
	call := func(ctx context.Context, s string) (string, error) {
		r, e := f.command(ctx, s)
		if s == "object-group fqdn Fresh description \"My list\"" {
			f.groups["Fresh"].Includes = []string{"external.example.net"}
		}
		return r, e
	}
	_, e := manageLists(context.Background(), call, "OpkgTun0", []string{"create", "Fresh", "My list", "vpn"})
	if e == nil || f.groups["Fresh"].RouteArgs != "" || slices.Contains(f.commands, "system configuration save") {
		t.Fatal("route created despite changed group", e, f.commands)
	}
}
func TestOfflineFullEditLostRemoveAckRestores(t *testing.T) {
	f := fixture()
	g := f.groups["domain-list7"]
	g.Includes = nil
	g.Excludes = nil
	for i := 0; i < 300; i++ {
		g.Includes = append(g.Includes, fmt.Sprintf("d%d.example.net", i))
	}
	call := func(ctx context.Context, s string) (string, error) {
		r, e := f.command(ctx, s)
		if s == "no object-group fqdn domain-list7 include d0.example.net" {
			return "", fmt.Errorf("lost ACK")
		}
		return r, e
	}
	_, e := manageLists(context.Background(), call, "OpkgTun0", []string{"edit", g.ID, "d0.example.net", "new.example.org"})
	if e == nil || len(g.Includes) != 300 || !slices.Contains(g.Includes, "d0.example.net") || slices.Contains(g.Includes, "new.example.org") || slices.Contains(f.commands, "system configuration save") {
		t.Fatal("lost remove ACK not compensated", e, f.commands)
	}
}
