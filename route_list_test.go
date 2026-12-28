package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// Model the small native CLI surface used by the manager. The program parses
// the same text returned by Keenetic, and must verify actual membership.
type listFixture struct {
	groups   map[string]*fqdnList
	commands []string
	fail     string
	silent   string
	extra    string
}

func fixture() *listFixture {
	return &listFixture{groups: map[string]*fqdnList{
		"domain-list7": {ID: "domain-list7", Description: "User list", Includes: []string{"example.com", "old.example.net"}, Excludes: []string{"private.example.com"}, Target: "OpkgTun0", RouteArgs: "OpkgTun0 auto"},
		"System":       {ID: "System", Description: "System list", Includes: []string{"netcraze.pro"}, Target: "ISP", RouteArgs: "ISP auto"},
	}}
}
func (f *listFixture) command(_ context.Context, s string) (string, error) {
	f.commands = append(f.commands, s)
	if s == f.fail {
		return "", fmt.Errorf("native failure")
	}
	if s == f.silent {
		return "OK", nil
	}
	if s == "show running-config" {
		var b strings.Builder
		for k, g := range f.groups {
			fmt.Fprintf(&b, "object-group fqdn %s\n    description %q\n", k, g.Description)
			for _, h := range g.Includes {
				fmt.Fprintf(&b, "    include %s\n", h)
			}
			for _, h := range g.Excludes {
				fmt.Fprintf(&b, "    exclude %s\n", h)
			}
			b.WriteString("!\n")
		}
		b.WriteString("dns-proxy\n")
		for k, g := range f.groups {
			if g.RouteArgs != "" {
				fmt.Fprintf(&b, "    route object-group %s %s\n", k, g.RouteArgs)
			}
		}
		b.WriteString("!\n" + f.extra)
		return b.String(), nil
	}
	if s == "system configuration save" {
		return "OK", nil
	}
	a := strings.Fields(s)
	if len(a) >= 3 && a[0] == "object-group" && a[1] == "fqdn" {
		k := a[2]
		g := f.groups[k]
		if len(a) == 3 {
			if g == nil {
				f.groups[k] = &fqdnList{ID: k}
			}
			return "OK", nil
		}
		if g == nil {
			return "", fmt.Errorf("unknown group")
		}
		switch a[3] {
		case "description":
			g.Description = strings.Trim(strings.Join(a[4:], " "), "\"")
		case "include":
			g.Includes = append(g.Includes, a[4])
		case "exclude":
			g.Excludes = append(g.Excludes, a[4])
		default:
			return "", fmt.Errorf("unknown include")
		}
		return "OK", nil
	}
	if len(a) >= 4 && a[0] == "no" && a[1] == "object-group" && a[2] == "fqdn" {
		k := a[3]
		g := f.groups[k]
		if len(a) == 4 {
			if g.RouteArgs != "" {
				return "", fmt.Errorf("route still references group")
			}
			delete(f.groups, k)
			return "OK", nil
		}
		switch a[4] {
		case "include":
			if len(a) == 5 {
				g.Includes = nil
			} else {
				g.Includes = without(g.Includes, a[5])
			}
		case "exclude":
			if len(a) == 5 {
				g.Excludes = nil
			} else {
				g.Excludes = without(g.Excludes, a[5])
			}
		}
		return "OK", nil
	}
	if len(a) >= 5 && strings.Join(a[:3], " ") == "dns-proxy route object-group" {
		g := f.groups[a[3]]
		g.Target = a[4]
		g.RouteArgs = strings.Join(a[4:], " ")
		return "OK", nil
	}
	if len(a) >= 5 && strings.Join(a[:4], " ") == "dns-proxy no route object-group" {
		if len(a) != 6 {
			return "", fmt.Errorf("invalid detach grammar")
		}
		if len(a) == 6 && strings.Contains(a[5], ".") {
			return "", fmt.Errorf("invalid gateway in detach")
		}
		g := f.groups[a[4]]
		g.Target = ""
		g.RouteArgs = ""
		return "OK", nil
	}
	return "", fmt.Errorf("unexpected native command %s", s)
}
func without(a []string, s string) []string {
	r := []string{}
	for _, x := range a {
		if x != s {
			r = append(r, x)
		}
	}
	return r
}
func okList(t *testing.T, f *listFixture, args ...string) string {
	t.Helper()
	s, e := manageLists(context.Background(), f.command, "OpkgTun0", args)
	if e != nil {
		t.Fatalf("%v: %v", args, e)
	}
	return s
}
func TestFullNativeListsLifecycle(t *testing.T) {
	f := fixture()
	if !strings.Contains(okList(t, f, "list"), "System") {
		t.Fatal("system group hidden")
	}
	okList(t, f, "create", "Fresh", "New service", "vpn")
	okList(t, f, "add", "Fresh", "example.org")
	okList(t, f, "exclude", "Fresh", "ads.example.org")
	okList(t, f, "rename", "domain-list7", "Renamed list")
	okList(t, f, "move", "domain-list7", "Fresh", "old.example.net")
	if f.groups["domain-list7"].Description != "Renamed list" || len(f.groups["domain-list7"].Includes) != 1 || len(f.groups["Fresh"].Includes) != 2 {
		t.Fatal("lifecycle changes not applied")
	}
	okList(t, f, "unexclude", "Fresh", "ads.example.org")
	okList(t, f, "remove", "Fresh", "example.org")
	okList(t, f, "route", "Fresh", "isp")
	okList(t, f, "clear", "Fresh")
	if f.groups["Fresh"].Target != "ISP" || len(f.groups["Fresh"].Includes) != 0 {
		t.Fatal("clear changed route")
	}
	okList(t, f, "delete", "Fresh")
	if f.groups["Fresh"] != nil {
		t.Fatal("list not removed")
	}
	okList(t, f, "rename", "System", "System renamed")
	if f.groups["System"].Description != "System renamed" {
		t.Fatal("origin restricted")
	}
}
func TestListCapacityAndIdempotence(t *testing.T) {
	f := fixture()
	g := f.groups["domain-list7"]
	g.Includes = nil
	g.Excludes = nil
	for i := 0; i < 300; i++ {
		g.Includes = append(g.Includes, fmt.Sprintf("d%d.example.net", i))
	}
	okList(t, f, "add", g.ID, g.Includes[0])
	if _, e := manageLists(context.Background(), f.command, "OpkgTun0", []string{"add", g.ID, "d300.example.net"}); e == nil {
		t.Fatal("limit exceeded")
	}
	if len(g.Includes) != 300 {
		t.Fatal("capacity altered")
	}
}
func TestMoveDoesNotLoseSourceOnNativeFailure(t *testing.T) {
	f := fixture()
	f.fail = "object-group fqdn System include old.example.net"
	_, e := manageLists(context.Background(), f.command, "OpkgTun0", []string{"move", "domain-list7", "System", "old.example.net"})
	if e == nil || len(f.groups["domain-list7"].Includes) != 2 {
		t.Fatal("source lost")
	}
}
func TestListSilentWriteAndReferences(t *testing.T) {
	f := fixture()
	f.silent = "object-group fqdn System include fresh.example.net"
	_, e := manageLists(context.Background(), f.command, "OpkgTun0", []string{"add", "System", "fresh.example.net"})
	if e == nil {
		t.Fatal("silent write accepted")
	}
	f.extra = "ip policy Custom\n    dns-proxy route object-group System ISP auto\n!\n"
	_, e = manageLists(context.Background(), f.command, "OpkgTun0", []string{"delete", "System"})
	if e == nil || f.groups["System"].Target != "ISP" {
		t.Fatal("dependent group deleted")
	}
}
func TestNativeItemsIPAndInvalid(t *testing.T) {
	f := fixture()
	for _, d := range []string{"ru", "xn--p1ai", "192.0.2.0/24", "2001:db8::/32"} {
		okList(t, f, "add", "System", d)
	}
	for _, d := range []string{"https://x.com", "bad host", "x.com; reboot", "*.example.com"} {
		if _, e := manageLists(context.Background(), f.command, "OpkgTun0", []string{"add", "System", d}); e == nil {
			t.Fatalf("invalid accepted %s", d)
		}
	}
}

func TestAutoDomainGroupCapacityCountsExclusions(t *testing.T) {
	var b strings.Builder
	b.WriteString("object-group fqdn Auto_Domains\n")
	for i := 0; i < 299; i++ {
		fmt.Fprintf(&b, " include d%d.example.net\n", i)
	}
	b.WriteString(" exclude blocked.example.org\n!\ndns-proxy\n route object-group Auto_Domains OpkgTun0 auto\n!\n")
	r := parseRoutes(b.String())
	if eligible(r, "new.example.com", "Auto_Domains", "OpkgTun0") {
		t.Fatal("auto-add exceeds 300 entries including exclusions")
	}
}
func TestEditAndDetachRoute(t *testing.T) {
	f := fixture()
	okList(t, f, "edit", "domain-list7", "old.example.net", "new.example.net")
	if !slices.Contains(f.groups["domain-list7"].Includes, "new.example.net") || slices.Contains(f.groups["domain-list7"].Includes, "old.example.net") {
		t.Fatal("edit failed")
	}
	okList(t, f, "route", "domain-list7", "none")
	if f.groups["domain-list7"].Target != "" {
		t.Fatal("route retained")
	}
}
func TestListLockOneWriter(t *testing.T) {
	p := t.TempDir()
	a, e := lockNativeLists(p)
	if e != nil {
		t.Fatal(e)
	}
	if b, e := lockNativeLists(p); e == nil {
		b.Close()
		t.Fatal("second writer accepted")
	}
	a.Close()
	b, e := lockNativeLists(p)
	if e != nil {
		t.Fatal(e)
	}
	b.Close()
}
func TestGatewayRouteDetachUsesInterface(t *testing.T) {
	f := fixture()
	g := f.groups["System"]
	g.Target = "192.0.2.1"
	g.RouteArgs = "192.0.2.1 ISP auto reject"
	okList(t, f, "route", "System", "none")
	if !slices.Contains(f.commands, "dns-proxy no route object-group System ISP") {
		t.Fatal("wrong gateway detach syntax")
	}
}
func TestBulkClearNativeCommands(t *testing.T) {
	f := fixture()
	okList(t, f, "clear", "domain-list7")
	if !slices.Contains(f.commands, "no object-group fqdn domain-list7 include") || !slices.Contains(f.commands, "no object-group fqdn domain-list7 exclude") {
		t.Fatalf("one native clear per collection required: %v", f.commands)
	}
}
func TestMoveExcludedDestinationHolds(t *testing.T) {
	f := fixture()
	f.groups["System"].Excludes = []string{"example.net"}
	_, e := manageLists(context.Background(), f.command, "OpkgTun0", []string{"move", "domain-list7", "System", "old.example.net"})
	if e == nil || !slices.Contains(f.groups["domain-list7"].Includes, "old.example.net") {
		t.Fatal("excluded destination loses route")
	}
	if slices.Contains(f.groups["System"].Includes, "old.example.net") {
		t.Fatal("unexpected destination write")
	}
}
func TestInvalidConfigDoesNotCreate(t *testing.T) {
	writes := 0
	call := func(_ context.Context, s string) (string, error) {
		if s == "show running-config" {
			return "ERROR response not configuration", nil
		}
		writes++
		return "OK", nil
	}
	_, e := manageLists(context.Background(), call, "OpkgTun0", []string{"create", "Test", "Test", "vpn"})
	if e == nil || writes != 0 {
		t.Fatal("non-config input accepted")
	}
}
func TestScopedRouteIsNotGlobal(t *testing.T) {
	raw := "object-group fqdn Auto_Domains\n!\nip policy User\n    dns-proxy\n        route object-group Auto_Domains OpkgTun0 auto\n!\n"
	r := parseRoutes(raw)
	if r.Target["Auto_Domains"] != "" || eligible(r, "new.example.com", "Auto_Domains", "OpkgTun0") {
		t.Fatal("policy-scoped route treated as global")
	}
}
func TestEditFullCapacityAndRollback(t *testing.T) {
	f := fixture()
	g := f.groups["domain-list7"]
	g.Includes = nil
	g.Excludes = nil
	for i := 0; i < 300; i++ {
		g.Includes = append(g.Includes, fmt.Sprintf("d%d.example.net", i))
	}
	okList(t, f, "edit", g.ID, "d0.example.net", "replacement.example.org")
	if len(g.Includes) != 300 || !slices.Contains(g.Includes, "replacement.example.org") {
		t.Fatal("300→300 replacement failed")
	}
	f.fail = "object-group fqdn domain-list7 include refused.example.org"
	_, e := manageLists(context.Background(), f.command, "OpkgTun0", []string{"edit", g.ID, "d1.example.net", "refused.example.org"})
	if e == nil || len(g.Includes) != 300 || !slices.Contains(g.Includes, "d1.example.net") {
		t.Fatal("failed replacement lost original")
	}
}

func TestReviewAutoReaddsExcludedDomain(t *testing.T) {
	raw := "object-group fqdn Auto_Domains\n exclude blocked.example.com\n!\ndns-proxy\n route object-group Auto_Domains OpkgTun0 auto\n!"
	r := parseRoutes(raw)
	if eligible(r, "x.blocked.example.com", "Auto_Domains", "OpkgTun0") {
		t.Fatal("RED: auto re-adds explicitly excluded domain")
	}
}
func TestReviewMoveLosesDestinationDuringRemoval(t *testing.T) {
	f := fixture()
	call := func(ctx context.Context, s string) (string, error) {
		res, e := f.command(ctx, s)
		if s == "no object-group fqdn domain-list7 include old.example.net" {
			f.groups["System"].Includes = without(f.groups["System"].Includes, "old.example.net")
		}
		return res, e
	}
	s, e := manageLists(context.Background(), call, "OpkgTun0", []string{"move", "domain-list7", "System", "old.example.net"})
	if e == nil && !slices.Contains(f.groups["System"].Includes, "old.example.net") && !slices.Contains(f.groups["domain-list7"].Includes, "old.example.net") {
		t.Fatalf("RED: %s despite loss in both after external race", s)
	}
}
func TestReviewRouteRejectLost(t *testing.T) {
	f := fixture()
	g := f.groups["domain-list7"]
	g.RouteArgs += " reject"
	call := func(ctx context.Context, s string) (string, error) {
		res, e := f.command(ctx, s)
		if strings.HasPrefix(s, "dns-proxy route object-group domain-list7 ISP") {
			g.RouteArgs = "ISP auto"
		}
		return res, e
	}
	s, e := manageLists(context.Background(), call, "OpkgTun0", []string{"route", "domain-list7", "isp"})
	if e == nil && !strings.Contains(g.RouteArgs, "reject") {
		t.Fatalf("RED: %s despite lost reject", s)
	}
}
