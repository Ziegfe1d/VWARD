package main

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"
)

func autoFixture() *listFixture {
	return &listFixture{groups: map[string]*fqdnList{
		"Auto_Domains":  {ID: "Auto_Domains", Target: "OpkgTun0", RouteArgs: "OpkgTun0 auto"},
		"domain-list7":  {ID: "domain-list7", Description: "YouTube", Target: "OpkgTun0", RouteArgs: "OpkgTun0 auto"},
		"domain-list19": {ID: "domain-list19", Description: "Meta", Target: "OpkgTun0", RouteArgs: "OpkgTun0 auto"},
		"domain-list22": {ID: "domain-list22", Description: "Supercell", Target: "OpkgTun0", RouteArgs: "OpkgTun0 auto"},
		"domain-list16": {ID: "domain-list16", Description: "Telegram", Target: "OpkgTun0", RouteArgs: "OpkgTun0 auto"},
	}}
}
func hasEntry(f *listFixture, g, d string) bool {
	return f.groups[g] != nil && slices.Contains(f.groups[g].Includes, d)
}
func TestAutoServiceClassification(t *testing.T) {
	f := autoFixture()
	for _, tc := range []struct{ d, g string }{
		{"www.instagram.com", "domain-list19"}, {"api.brawlstars.com", "domain-list22"}, {"rr1.googlevideo.com", "domain-list7"}, {"youtubei.googleapis.com", "domain-list7"}, {"api.telegram.org", "domain-list16"},
		{"cdn.googleapis.com", "Auto_Domains"}, {"cdn.cloudfront.net", "Auto_Domains"}, {"notyoutube.com", "Auto_Domains"}, {"www.example.net", "Auto_Domains"},
	} {
		_, e := applyAutoDomain(context.Background(), f.command, "Auto_Domains", "OpkgTun0", tc.d, nil, time.Now(), func() bool { return true })
		if e != nil || !hasEntry(f, tc.g, tc.d) {
			t.Errorf("%s expected %s, groups=%v err=%v", tc.d, tc.g, f.groups, e)
		}
	}
}
func TestAutoNoOverrideAndAmbiguity(t *testing.T) {
	f := autoFixture()
	f.groups["domain-list7"].Target = "ISP"
	f.groups["domain-list7"].RouteArgs = "ISP auto"
	_, _ = applyAutoDomain(context.Background(), f.command, "Auto_Domains", "OpkgTun0", "youtube.com", nil, time.Now(), func() bool { return true })
	if len(f.commands) != 1 {
		t.Fatalf("ISP group wrote %v", f.commands)
	}
	f = autoFixture()
	f.groups["other"] = &fqdnList{ID: "other", Description: "Instagram", Target: "OpkgTun0", RouteArgs: "OpkgTun0 auto"}
	_, _ = applyAutoDomain(context.Background(), f.command, "Auto_Domains", "OpkgTun0", "cdninstagram.com", nil, time.Now(), func() bool { return true })
	if !hasEntry(f, "Auto_Domains", "cdninstagram.com") {
		t.Fatal("ambiguous service should fall back Auto")
	}
	f = autoFixture()
	f.groups["domain-list7"].Excludes = []string{"youtube.com"}
	_, _ = applyAutoDomain(context.Background(), f.command, "Auto_Domains", "OpkgTun0", "www.youtube.com", nil, time.Now(), func() bool { return true })
	if len(f.commands) != 1 {
		t.Fatalf("ignored exclusion %v", f.commands)
	}
	f = autoFixture()
	f.groups["manual"] = &fqdnList{ID: "manual", Includes: []string{"example.org"}}
	_, _ = applyAutoDomain(context.Background(), f.command, "Auto_Domains", "OpkgTun0", "www.example.org", nil, time.Now(), func() bool { return true })
	if len(f.commands) != 1 {
		t.Fatal("manual overlap ignored")
	}
	f = autoFixture()
	for _, d := range []string{"example.ru", "example.xn--p1ai", "example.local"} {
		_, _ = applyAutoDomain(context.Background(), f.command, "Auto_Domains", "OpkgTun0", d, nil, time.Now(), func() bool { return true })
	}
	if len(f.commands) > 3 {
		t.Fatal("RU/local write")
	}
}
func TestAutoMoveAddBeforeRemove(t *testing.T) {
	f := autoFixture()
	f.groups["Auto_Domains"].Includes = []string{"www.youtube.com", "example.org"}
	_, e := applyAutoDomain(context.Background(), f.command, "Auto_Domains", "OpkgTun0", "www.youtube.com", nil, time.Now(), func() bool { return true })
	if e != nil || !hasEntry(f, "domain-list7", "www.youtube.com") || hasEntry(f, "Auto_Domains", "www.youtube.com") || !hasEntry(f, "Auto_Domains", "example.org") {
		t.Fatalf("move incorrect: %v %v", f.commands, e)
	}
	ai := slices.Index(f.commands, "object-group fqdn domain-list7 include www.youtube.com")
	di := slices.Index(f.commands, "no object-group fqdn Auto_Domains include www.youtube.com")
	if ai < 0 || di <= ai+1 || f.commands[ai+1] != "show running-config" {
		t.Fatalf("not add/readback/remove: %v", f.commands)
	}
	if strings.Count(strings.Join(f.commands, "\n"), "system configuration save") != 1 {
		t.Fatal("save not once")
	}
	for _, silent := range []bool{false, true} {
		f = autoFixture()
		f.groups["Auto_Domains"].Includes = []string{"www.youtube.com"}
		if silent {
			f.silent = "object-group fqdn domain-list7 include www.youtube.com"
		} else {
			f.fail = "object-group fqdn domain-list7 include www.youtube.com"
		}
		_, _ = applyAutoDomain(context.Background(), f.command, "Auto_Domains", "OpkgTun0", "www.youtube.com", nil, time.Now(), func() bool { return true })
		if !hasEntry(f, "Auto_Domains", "www.youtube.com") {
			t.Fatal("lost original")
		}
	}
}
func TestAutoOverflowActiveCreatesNextOnly(t *testing.T) {
	f := autoFixture()
	g := f.groups["Auto_Domains"]
	for i := 0; i < 269; i++ {
		g.Includes = append(g.Includes, fmt.Sprintf("d%d.example.net", i))
	}
	g.Excludes = []string{"excluded.example.net"}
	_, e := applyAutoDomain(context.Background(), f.command, "Auto_Domains", "OpkgTun0", "fresh.example.com", nil, time.Now(), func() bool { return true })
	if e != nil || !hasEntry(f, "Auto_Domains_2", "fresh.example.com") || len(g.Includes) != 269 || len(g.Excludes) != 1 {
		t.Fatalf("overflow should create next without deleting unknown: %v %v", f.commands, e)
	}
	if f.groups["Auto_Domains_2"].Target != "OpkgTun0" {
		t.Fatal("wrong overflow route")
	}
	if strings.Count(strings.Join(f.commands, "\n"), "system configuration save") != 1 {
		t.Fatal("save not once")
	}
}
func TestAutoStaleOnlyOwnedAtThreshold(t *testing.T) {
	f := autoFixture()
	g := f.groups["Auto_Domains"]
	for i := 0; i < 270; i++ {
		g.Includes = append(g.Includes, fmt.Sprintf("d%d.example.net", i))
	}
	g.Includes[0] = "used.example.net"
	g.Includes[1] = "stale.example.net"
	g.Includes[2] = "192.0.2.1"
	f.groups["manual"] = &fqdnList{ID: "manual", Includes: []string{"old.manual.net"}, Target: "OpkgTun0", RouteArgs: "OpkgTun0 auto"}
	now := time.Now()
	old := now.AddDate(0, 0, -31)
	b := newAutoSeenBook("", old)
	for _, d := range f.groups["Auto_Domains"].Includes {
		b.record("Auto_Domains", d, old)
	}
	b.sync(f.groups, "Auto_Domains", "OpkgTun0", old)
	b.observe("www.used.example.net", now)
	_, e := applyAutoDomain(context.Background(), f.command, "Auto_Domains", "OpkgTun0", "fresh.example.com", b, now, func() bool { return true })
	if e != nil || !hasEntry(f, "Auto_Domains", "used.example.net") || hasEntry(f, "Auto_Domains", "stale.example.net") || !hasEntry(f, "Auto_Domains", "192.0.2.1") || !hasEntry(f, "manual", "old.manual.net") || !hasEntry(f, "Auto_Domains", "fresh.example.com") {
		t.Fatalf("stale policy: %v %v", f.commands, e)
	}
}
func TestAutoObservationUnknownAndClockHold(t *testing.T) {
	now := time.Now()
	f := autoFixture()
	f.groups["Auto_Domains"].Includes = []string{"example.net"}
	b := newAutoSeenBook("", now)
	b.record("Auto_Domains", "example.net", now)
	b.sync(f.groups, "Auto_Domains", "OpkgTun0", now)
	if b.stale("example.net", now) || b.stale("unknown.net", now.AddDate(0, 0, 90)) {
		t.Fatal("unobserved baseline or unknown declared stale")
	}
	b.observe("www.example.net", now.Add(2*time.Hour))
	if b.stale("example.net", now.AddDate(0, 0, 30)) {
		t.Fatal("subdomain not usage")
	}
	if !b.stale("example.net", now.AddDate(0, 0, 31)) {
		t.Fatal("valid old state not stale")
	}
	b.observe("www.example.net", now.Add(-time.Hour))
	if b.stale("example.net", now.AddDate(0, 0, 28)) {
		t.Fatal("clock discontinuity wrongly permitted stale")
	}
}
func TestAutoObservationNotDroppedByFullProbeQueue(t *testing.T) {
	ch := make(chan string, 1)
	ch <- "other.example.net"
	got := ""
	publishDNSHost("a.example.net", ch, func(d string) { got = d })
	if got != "a.example.net" || <-ch != "other.example.net" {
		t.Fatal("full probing queue lost observation")
	}
}
func TestAutoReferencesAndPartialGroupHold(t *testing.T) {
	f := autoFixture()
	f.extra = "ip policy rule object-group domain-list7\n!\n"
	_, _ = applyAutoDomain(context.Background(), f.command, "Auto_Domains", "OpkgTun0", "youtube.com", nil, time.Now(), func() bool { return true })
	if len(f.commands) != 1 {
		t.Fatalf("policy-scoped group changed %v", f.commands)
	}
	f = autoFixture()
	f.extra = "ip policy rule object-group Auto_Domains\n!\n"
	_, _ = applyAutoDomain(context.Background(), f.command, "Auto_Domains", "OpkgTun0", "fresh.example.com", nil, time.Now(), func() bool { return true })
	if len(f.commands) != 1 {
		t.Fatalf("referenced Auto changed %v", f.commands)
	}
	f = autoFixture()
	for i := 0; i < 270; i++ {
		f.groups["Auto_Domains"].Includes = append(f.groups["Auto_Domains"].Includes, fmt.Sprintf("d%d.example.net", i))
	}
	f.groups["Auto_Domains_2"] = &fqdnList{ID: "Auto_Domains_2"}
	_, _ = applyAutoDomain(context.Background(), f.command, "Auto_Domains", "OpkgTun0", "fresh.example.com", nil, time.Now(), func() bool { return true })
	if f.groups["Auto_Domains_3"] != nil {
		t.Fatal("partial reserved group generated another group")
	}
}
func TestAutoBookUncleanRebootAndDailyFlush(t *testing.T) {
	p := t.TempDir() + "/auto.json"
	now := time.Now()
	old := now.AddDate(0, 0, -31)
	f := autoFixture()
	f.groups["Auto_Domains"].Includes = []string{"example.net"}
	b := newAutoSeenBook(p, old)
	for _, d := range f.groups["Auto_Domains"].Includes {
		b.record("Auto_Domains", d, old)
	}
	b.sync(f.groups, "Auto_Domains", "OpkgTun0", old)
	b.observe("unused.other.net", old)
	b.flush(now, false, true) // crash; persisted old timestamp must not authorize stale
	b2 := newAutoSeenBook(p, now)
	b2.sync(f.groups, "Auto_Domains", "OpkgTun0", now)
	b2.observe("other.net", now)
	if b2.stale("example.net", now) {
		t.Fatal("unclean reboot treated old evidence as stale")
	}
	b2.flush(now, true, true)
	b3 := newAutoSeenBook(p, now.Add(time.Hour))
	b3.sync(f.groups, "Auto_Domains", "OpkgTun0", now.Add(time.Hour))
	b3.observe("foo.example.net", now.Add(time.Hour))
	if b3.stale("example.net", now.AddDate(0, 0, 30)) {
		t.Fatal("clean restart lost latest activity")
	}
}

type testAutoLock struct{}

func (testAutoLock) Close() error { return nil }
func TestAutoWorkerProbeAndEpochSafety(t *testing.T) {
	f := autoFixture()
	permit := true
	probes := 0
	lock := func() (io.Closer, error) { return testAutoLock{}, nil }
	probe := func(_ context.Context, _ string) bool { probes++; permit = false; return true }
	_, e := autoDomainStep(context.Background(), f.command, "Auto_Domains", "OpkgTun0", "youtube.com", nil, func() bool { return permit }, probe, lock)
	if e != nil || probes != 1 || len(f.commands) != 1 {
		t.Fatalf("epoch changed during probe: %v %v", f.commands, e)
	}
	f = autoFixture()
	f.groups["Auto_Domains"].Includes = []string{"www.youtube.com"}
	permit = true
	probes = 0
	_, e = autoDomainStep(context.Background(), f.command, "Auto_Domains", "OpkgTun0", "www.youtube.com", nil, func() bool { return permit }, probe, lock)
	if e != nil || probes != 0 || !hasEntry(f, "domain-list7", "www.youtube.com") || hasEntry(f, "Auto_Domains", "www.youtube.com") {
		t.Fatalf("exact migration should not require redundant probe: %v %v", f.commands, e)
	}
	f = autoFixture()
	permit = true
	_, e = autoDomainStep(context.Background(), f.command, "Auto_Domains", "OpkgTun0", "new.example.net", nil, func() bool { return permit }, func(context.Context, string) bool { return false }, lock)
	if e != nil || len(f.commands) != 1 {
		t.Fatal("failed probe admitted")
	}
}
func TestAutoMoveFailureKeepsBothOrOriginal(t *testing.T) {
	f := autoFixture()
	f.groups["Auto_Domains"].Includes = []string{"www.youtube.com"}
	f.fail = "no object-group fqdn Auto_Domains include www.youtube.com"
	_, e := applyAutoDomain(context.Background(), f.command, "Auto_Domains", "OpkgTun0", "www.youtube.com", nil, time.Now(), func() bool { return true })
	if e == nil || !hasEntry(f, "Auto_Domains", "www.youtube.com") || !hasEntry(f, "domain-list7", "www.youtube.com") {
		t.Fatal("move failure lost data")
	}
}
func TestAutoCapAndKnownServiceFullFallback(t *testing.T) {
	f := autoFixture()
	for i := 0; i < 299; i++ {
		f.groups["domain-list7"].Includes = append(f.groups["domain-list7"].Includes, fmt.Sprintf("u%d.test.net", i))
	}
	f.groups["domain-list7"].Excludes = []string{"excluded.test.net"}
	_, e := applyAutoDomain(context.Background(), f.command, "Auto_Domains", "OpkgTun0", "www.youtube.com", nil, time.Now(), func() bool { return true })
	if e != nil || !hasEntry(f, "Auto_Domains", "www.youtube.com") || len(f.groups["domain-list7"].Includes) != 299 {
		t.Fatal("service cap did not fall back")
	}
}
func TestAutoReAddAfterStale(t *testing.T) {
	f := autoFixture()
	g := f.groups["Auto_Domains"]
	for i := 0; i < 270; i++ {
		g.Includes = append(g.Includes, fmt.Sprintf("d%d.example.net", i))
	}
	now := time.Now()
	old := now.AddDate(0, 0, -31)
	b := newAutoSeenBook("", old)
	for _, d := range f.groups["Auto_Domains"].Includes {
		b.record("Auto_Domains", d, old)
	}
	b.sync(f.groups, "Auto_Domains", "OpkgTun0", old)
	b.observe("unrelated.net", now)
	stale := g.Includes[0]
	if _, e := applyAutoDomain(context.Background(), f.command, "Auto_Domains", "OpkgTun0", "fresh.example.com", b, now, func() bool { return true }); e != nil || hasEntry(f, "Auto_Domains", stale) {
		t.Fatalf("stale not removed: %v", e)
	}
	if _, e := applyAutoDomain(context.Background(), f.command, "Auto_Domains", "OpkgTun0", stale, b, now, func() bool { return true }); e != nil {
		t.Fatal(e)
	}
	if !hasEntry(f, "Auto_Domains", stale) && !hasEntry(f, "Auto_Domains_2", stale) {
		t.Fatal("stale hostname cannot be re-added")
	}
}
func TestAutoStaleMovePreviewCannotBecomeUnprobedAdd(t *testing.T) {
	old := autoFixture()
	old.groups["Auto_Domains"].Includes = []string{"www.youtube.com"}
	actual := autoFixture()
	_, e := autoDomainStep(context.Background(), actual.command, "Auto_Domains", "OpkgTun0", "www.youtube.com", nil, func() bool { return true }, func(context.Context, string) bool { t.Fatal("preview was exact migration"); return false }, func() (io.Closer, error) { return testAutoLock{}, nil }, func(ctx context.Context) (map[string]*fqdnList, error) { return readNativeLists(ctx, old.command) })
	if e != nil || len(actual.commands) != 1 || hasEntry(actual, "domain-list7", "www.youtube.com") {
		t.Fatalf("stale move preview became an unprobed add: %v %v", actual.commands, e)
	}
}
func TestAutoStaleNeverDeletesIPLiteral(t *testing.T) {
	f := autoFixture()
	g := f.groups["Auto_Domains"]
	g.Includes = []string{"192.0.2.1"}
	for i := 1; i < 270; i++ {
		g.Includes = append(g.Includes, fmt.Sprintf("d%d.example.net", i))
	}
	now := time.Now()
	old := now.AddDate(0, 0, -31)
	b := newAutoSeenBook("", old)
	for _, d := range f.groups["Auto_Domains"].Includes {
		b.record("Auto_Domains", d, old)
	}
	b.sync(f.groups, "Auto_Domains", "OpkgTun0", old)
	b.observe("other.net", now)
	_, e := applyAutoDomain(context.Background(), f.command, "Auto_Domains", "OpkgTun0", "fresh.example.com", b, now, func() bool { return true })
	if e != nil || !hasEntry(f, "Auto_Domains", "192.0.2.1") {
		t.Fatalf("IP entry removed: %v %v", f.commands, e)
	}
}
