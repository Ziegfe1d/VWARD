package main

import (
	"context"
	"slices"
	"testing"
	"time"
)

// A web/native edit outside domains.lock can complete between the initial
// authoritative read and post-write readback. The latter must not certify
// a conflicting route or persist it merely because the destination contains
// the requested FQDN.
func TestAutoLateNativeConflictDoesNotSave(t *testing.T) {
	for _, tc := range []struct{ name, d, dest, at, include, exclude string }{
		{"fresh-fallback-isp-parent", "new.example.net", "Auto_Domains", "add", "example.net", ""},
		{"fresh-service-isp-parent", "api.instagram.com", "domain-list19", "add", "instagram.com", ""},
		{"fresh-fallback-exclusion", "new.example.net", "Auto_Domains", "add", "", "example.net"},
		{"move-after-removal-isp-parent", "www.youtube.com", "domain-list7", "remove", "youtube.com", ""},
		{"move-after-removal-exclusion", "www.youtube.com", "domain-list7", "remove", "", "youtube.com"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := autoFixture()
			other := &fqdnList{ID: "provider-rule", Target: "ISP", RouteArgs: "ISP auto", Includes: []string{"untouched.example.test"}}
			f.groups[other.ID] = other
			if tc.at == "remove" {
				f.groups["Auto_Domains"].Includes = []string{tc.d, "keep.example.test"}
			}
			call := func(ctx context.Context, s string) (string, error) {
				out, e := f.command(ctx, s)
				if s == "object-group fqdn "+tc.dest+" include "+tc.d && tc.at == "add" || s == "no object-group fqdn Auto_Domains include "+tc.d && tc.at == "remove" {
					if tc.include != "" {
						other.Includes = append(other.Includes, tc.include)
					}
					if tc.exclude != "" {
						other.Excludes = append(other.Excludes, tc.exclude)
					}
				}
				return out, e
			}
			now := time.Now()
			book := newAutoSeenBook("", now)
			out, e := applyAutoDomain(context.Background(), call, "Auto_Domains", "OpkgTun0", tc.d, book, now, func() bool { return true })
			t.Logf("result=%q error=%v saves=%d", out, e, lateConflictCountCommand(f.commands, "system configuration save"))
			if out != "" || e == nil || slices.Contains(f.commands, "system configuration save") {
				t.Errorf("unsafe success/save: %q, %v, %v", out, e, f.commands)
			}
			if _, exists := book.entries[tc.d]; exists {
				t.Fatal("conflicting entry gained automatic ownership")
			}
			// Own runtime write may have happened. Do not silently undo an
			// external policy edit without a native CAS. No further commands.
			if !hasEntry(f, tc.dest, tc.d) || f.commands[len(f.commands)-1] != "show running-config" {
				t.Fatalf("conflict may not justify compensating writes: %v", f.commands)
			}
			if !slices.Contains(other.Includes, "untouched.example.test") || tc.include != "" && !slices.Contains(other.Includes, tc.include) || tc.exclude != "" && !slices.Contains(other.Excludes, tc.exclude) {
				t.Fatalf("external edit overwritten")
			}
		})
	}
}

func lateConflictCountCommand(cmds []string, name string) int {
	n := 0
	for _, c := range cmds {
		if c == name {
			n++
		}
	}
	return n
}

func TestAutoLateUnrelatedNativeEditStillSaves(t *testing.T) {
	f := autoFixture()
	d := "new.example.net"
	other := &fqdnList{ID: "provider-rule", Target: "ISP", RouteArgs: "ISP auto", Includes: []string{"untouched.example.test"}}
	f.groups[other.ID] = other
	call := func(ctx context.Context, s string) (string, error) {
		out, e := f.command(ctx, s)
		if s == "object-group fqdn Auto_Domains include "+d {
			other.Includes = append(other.Includes, "another.example.test", "192.0.2.1")
		}
		return out, e
	}
	now := time.Now()
	book := newAutoSeenBook("", now)
	out, e := applyAutoDomain(context.Background(), call, "Auto_Domains", "OpkgTun0", d, book, now, func() bool { return true })
	if out != "Auto_Domains" || e != nil || lateConflictCountCommand(f.commands, "system configuration save") != 1 || !hasEntry(f, out, d) || len(other.Includes) != 3 || book.entries[d].Group != out {
		t.Fatalf("valid independent edit unexpectedly blocked: %q, %v, %v", out, e, f.commands)
	}
	t.Logf("independent external edit allowed, one save, own receipt confirmed")
}

func TestAutoLateServicePolicyChangeDoesNotSave(t *testing.T) {
	for _, tc := range []struct {
		name, d, dest, service, route string
		move                          bool
	}{
		{"same-service-ISP-alias", "api.instagram.com", "domain-list19", "Instagram", "ISP", false},
		{"same-service-VPN-alias", "api.instagram.com", "domain-list19", "Instagram", "OpkgTun0", false},
		{"same-service-ISP-alias-after-move", "www.youtube.com", "domain-list7", "YouTube", "ISP", true},
		{"fallback-new-service-VPN", "api.instagram.com", "Auto_Domains", "Instagram", "OpkgTun0", false},
		{"fallback-new-service-ISP", "api.instagram.com", "Auto_Domains", "Instagram", "ISP", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := autoFixture()
			if tc.dest == "Auto_Domains" {
				delete(f.groups, "domain-list19")
			}
			if tc.move {
				f.groups["Auto_Domains"].Includes = []string{tc.d}
			}
			call := func(ctx context.Context, s string) (string, error) {
				out, e := f.command(ctx, s)
				if !tc.move && s == "object-group fqdn "+tc.dest+" include "+tc.d || tc.move && s == "no object-group fqdn Auto_Domains include "+tc.d {
					f.groups["external-service"] = &fqdnList{ID: "external-service", Description: tc.service, Target: tc.route, RouteArgs: tc.route + " auto"}
				}
				return out, e
			}
			now := time.Now()
			b := newAutoSeenBook("", now)
			out, e := applyAutoDomain(context.Background(), call, "Auto_Domains", "OpkgTun0", tc.d, b, now, func() bool { return true })
			t.Logf("result=%q error=%v saves=%d", out, e, lateConflictCountCommand(f.commands, "system configuration save"))
			if out != "" || e == nil || lateConflictCountCommand(f.commands, "system configuration save") != 0 {
				t.Errorf("stale classification saved: %q, %v, %v", out, e, f.commands)
			}
			if g := f.groups["external-service"]; g == nil || g.Description != tc.service || g.RouteArgs != tc.route+" auto" || len(g.Includes) != 0 {
				t.Fatal("external change overwritten")
			}
			if _, ok := b.entries[tc.d]; ok {
				t.Fatal("conflicting receipt granted")
			}
		})
	}
}
