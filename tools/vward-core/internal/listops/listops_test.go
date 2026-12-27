package listops

import (
	"strings"
	"testing"
	"time"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/rci"
)

type router struct {
	m       *ndm.Model
	batches [][]string
}

func (f *router) Read([]string) (*ndm.Model, error) { return f.m.Clone(), nil }
func (f *router) Send(cmds []string) ([]rci.Result, error) {
	f.batches = append(f.batches, cmds)
	var out []rci.Result
	for _, c := range cmds {
		if c != "system configuration save" {
			if err := f.m.Apply(c); err != nil {
				return nil, err
			}
		}
		out = append(out, rci.Result{Command: c})
	}
	return out, nil
}

const cfg = `object-group fqdn domain-list0
 description Telegram
 include t.me
 include telegram.org
!
object-group fqdn domain-list5
 include youtube.com
!
object-group fqdn AdaptiveAuto
 include blocked.example.com
!
dns-proxy
 route object-group domain-list0 OpkgTun4 auto
 route object-group domain-list5 OpkgTun4 auto
 route object-group AdaptiveAuto OpkgTun4 auto
!
ip route 8.8.8.0 255.255.255.0 OpkgTun4 auto
`

func run(t *testing.T, op Op) (*Result, *router, *ndm.Model) {
	t.Helper()
	r := &router{m: ndm.ParseRunning(cfg)}
	before := r.m.Clone()
	res, err := Run(r, &journal.Journal{Dir: t.TempDir()}, op, time.Unix(1000, 0))
	if err != nil {
		t.Fatalf("%+v: %v", op, err)
	}
	return res, r, before
}

func cmds(r *router) []string {
	var out []string
	for _, b := range r.batches {
		for _, c := range b {
			if c != "system configuration save" {
				out = append(out, c)
			}
		}
	}
	return out
}

func same(t *testing.T, r *router, before *ndm.Model, areas ...string) {
	t.Helper()
	for _, a := range areas {
		if r.m.Fingerprint(a) != before.Fingerprint(a) {
			t.Fatalf("%s changed", a)
		}
	}
}

var untouched = []string{"group:AdaptiveAuto", "route:AdaptiveAuto"}

func TestAddRemove(t *testing.T) {
	res, r, before := run(t, Op{Kind: "add", Group: "domain-list0", Domain: "Telegram.ME."})
	if res.State != "changed" || strings.Join(cmds(r), "|") != "object-group fqdn domain-list0 include telegram.me" {
		t.Fatalf("add: %+v %q", res, cmds(r))
	}
	same(t, r, before, append(untouched, "group:domain-list5", "route:domain-list0")...)
	res, r, _ = run(t, Op{Kind: "add", Group: "domain-list0", Domain: "t.me"})
	if res.State != "unchanged" || len(r.batches) != 0 {
		t.Fatalf("already there: %+v", res)
	}
	res, r, _ = run(t, Op{Kind: "remove", Group: "domain-list0", Domain: "t.me"})
	if res.State != "changed" || strings.Join(cmds(r), "|") != "no object-group fqdn domain-list0 include t.me" {
		t.Fatalf("remove: %+v %q", res, cmds(r))
	}
}

// The owner adds a domain Autopodbor already routes: added (the owner's choice), AdaptiveAuto
// itself is not touched.
func TestOwnerCommandOverCoverage(t *testing.T) {
	res, r, before := run(t, Op{Kind: "add", Group: "domain-list5", Domain: "blocked.example.com"})
	if res.State != "changed" || len(cmds(r)) != 1 {
		t.Fatalf("%+v %q", res, cmds(r))
	}
	same(t, r, before, untouched...)
}

func TestRouteMove(t *testing.T) {
	res, r, before := run(t, Op{Kind: "route", Group: "domain-list0", Target: "Wireguard1", Options: "auto"})
	got := strings.Join(cmds(r), "|")
	if res.State != "changed" || !strings.Contains(got, "dns-proxy route object-group domain-list0 Wireguard1 auto") || !strings.Contains(got, "dns-proxy no route object-group domain-list0 OpkgTun4") {
		t.Fatalf("route: %+v %q", res, got)
	}
	if len(r.batches) != 2 { // the batch and the save
		t.Fatalf("one batch: %q", r.batches)
	}
	same(t, r, before, append(untouched, "group:domain-list0")...)
	res, r, _ = run(t, Op{Kind: "route", Group: "domain-list0", NoRoute: true})
	if res.State != "changed" || len(r.m.RoutesOf("domain-list0")) != 0 {
		t.Fatalf("no route: %+v", res)
	}
}

func TestClearDeleteMerge(t *testing.T) {
	res, r, _ := run(t, Op{Kind: "clear", Group: "domain-list0"})
	if res.State != "changed" || len(r.m.Groups["domain-list0"].Include) != 0 || len(r.m.RoutesOf("domain-list0")) != 1 {
		t.Fatalf("clear: %+v", res)
	}
	res, r, before := run(t, Op{Kind: "delete", Group: "domain-list5"})
	if res.State != "changed" || r.m.Groups["domain-list5"] != nil || len(r.m.RoutesOf("domain-list5")) != 0 {
		t.Fatalf("delete: %+v", res)
	}
	same(t, r, before, append(untouched, "group:domain-list0", "route:domain-list0")...)
	res, r, before = run(t, Op{Kind: "merge", Src: "domain-list5", Group: "domain-list0"})
	if res.State != "changed" || r.m.Groups["domain-list5"] != nil || !contains(r.m.Groups["domain-list0"].Include, "youtube.com") || len(r.m.RoutesOf("domain-list0")) != 1 {
		t.Fatalf("merge: %+v", res)
	}
	if len(r.batches) != 2 {
		t.Fatalf("merge is one batch: %q", r.batches)
	}
	same(t, r, before, untouched...)
}

func TestRefused(t *testing.T) {
	for _, op := range []Op{
		{Kind: "add", Group: "AdaptiveAuto", Domain: "x.example.com"},
		{Kind: "delete", Group: "AdaptiveAuto"},
		{Kind: "add", Group: "nosuchlist", Domain: "x.example.com"},
		{Kind: "add", Group: "domain-list0", Domain: "bad domain"},
		{Kind: "merge", Src: "domain-list0", Group: "domain-list0"},
		{Kind: "route", Group: "domain-list0", Target: "OpkgTun4; erase"},
		{Kind: "add", Group: "bad name!", Domain: "x.example.com"},
		{Kind: "unknown", Group: "domain-list0"},
	} {
		res, r, _ := run(t, op)
		if res.State != "refused" || len(r.batches) != 0 {
			t.Fatalf("%+v must be refused before anything is sent: %+v", op, res)
		}
	}
}

func TestBlockedJournal(t *testing.T) {
	r := &router{m: ndm.ParseRunning(cfg)}
	j := &journal.Journal{Dir: t.TempDir()}
	j.Begin(journal.Pending{Op: "stuck", Pre: map[string]string{"group:x": "a"}, Post: map[string]string{"group:x": "b"}})
	res, err := Run(r, j, Op{Kind: "add", Group: "domain-list0", Domain: "a.example.com"}, time.Unix(1, 0))
	if err != nil || res.State != "blocked" || len(r.batches) != 0 {
		t.Fatalf("an open operation blocks: %v %+v", err, res)
	}
}

func TestExcludeUnexclude(t *testing.T) {
	res, r, before := run(t, Op{Kind: "exclude", Group: "domain-list0", Domain: "kids.t.me"})
	if res.State != "changed" || strings.Join(cmds(r), "|") != "object-group fqdn domain-list0 exclude kids.t.me" {
		t.Fatalf("exclude: %+v %q", res, cmds(r))
	}
	if !contains(r.m.Groups["domain-list0"].Exclude, "kids.t.me") || len(r.m.Groups["domain-list0"].Include) != len(before.Groups["domain-list0"].Include) {
		t.Fatal("exclude changed more than the exclusion")
	}
	r.m.Apply("object-group fqdn domain-list5 exclude music.youtube.com")
	res, err := Run(r, &journal.Journal{Dir: t.TempDir()}, Op{Kind: "unexclude", Group: "domain-list5", Domain: "music.youtube.com"}, time.Unix(2, 0))
	if err != nil || res.State != "changed" || len(r.m.Groups["domain-list5"].Exclude) != 0 {
		t.Fatalf("unexclude: %v %+v", err, res)
	}
}

func TestUnadaptAndPin(t *testing.T) {
	res, r, before := run(t, Op{Kind: "unadapt", Domain: "blocked.example.com"})
	if res.State != "changed" || strings.Join(cmds(r), "|") != "no object-group fqdn AdaptiveAuto include blocked.example.com" {
		t.Fatalf("unadapt: %+v %q", res, cmds(r))
	}
	same(t, r, before, "route:AdaptiveAuto", "group:domain-list0", "group:domain-list5")
	res, r, before = run(t, Op{Kind: "pin", Group: "domain-list5", Domain: "blocked.example.com"})
	got := cmds(r)
	if res.State != "changed" || len(r.batches) != 2 || len(got) != 2 ||
		!contains(got, "object-group fqdn domain-list5 include blocked.example.com") ||
		!contains(got, "no object-group fqdn AdaptiveAuto include blocked.example.com") {
		t.Fatalf("pin: one batch, the name into the list and out of AdaptiveAuto: %+v %q", res, r.batches)
	}
	same(t, r, before, "route:AdaptiveAuto", "route:domain-list5", "group:domain-list0")
	// AdaptiveAuto is still not a list for the other operations.
	if res, _, _ := run(t, Op{Kind: "add", Group: "AdaptiveAuto", Domain: "x.example.com"}); res.State != "refused" {
		t.Fatalf("add into AdaptiveAuto: %+v", res)
	}
}

func TestRetarget(t *testing.T) {
	res, r, before := run(t, Op{Kind: "retarget", From: "OpkgTun4", Target: "Wireguard1", Groups: []string{"domain-list0", "AdaptiveAuto"}})
	if res.State != "changed" || len(r.batches) != 2 {
		t.Fatalf("retarget: one batch: %+v %q", res, r.batches)
	}
	for _, g := range []string{"domain-list0", "AdaptiveAuto"} {
		rs := r.m.RoutesOf(g)
		if len(rs) != 1 || rs[0].Target != "Wireguard1" || rs[0].Options != "auto" {
			t.Fatalf("%s: %+v", g, rs)
		}
	}
	same(t, r, before, "group:domain-list0", "group:AdaptiveAuto", "route:domain-list5", "group:domain-list5")
	// A group routed elsewhere is not moved silently.
	if res, r, _ := run(t, Op{Kind: "retarget", From: "Wireguard9", Target: "Wireguard1", Groups: []string{"domain-list0"}}); res.State != "refused" || len(r.batches) != 0 {
		t.Fatalf("routed elsewhere: %+v", res)
	}
}

// Retarget is used by the guard only after a fresh ordinary-AUTO check.
// If a native owner adds reject before the Go writer takes its own image,
// the exact options must stay protected, not degrade to the route command's default.
func TestRetargetPreservesReject(t *testing.T) {
	r := &router{m: ndm.ParseRunning(strings.Replace(cfg, "route object-group domain-list0 OpkgTun4 auto", "route object-group domain-list0 OpkgTun4 auto reject", 1))}
	before := r.m.Clone()
	res, err := Run(r, &journal.Journal{Dir: t.TempDir()}, Op{Kind: "retarget", From: "OpkgTun4", Target: "Wireguard1", Groups: []string{"domain-list0"}}, time.Unix(1000, 0))
	if err != nil || res.State != "refused" || len(r.batches) != 0 {
		t.Fatalf("unowned protected retarget must be refused: %+v %v; commands=%q", res, err, cmds(r))
	}
	rs := r.m.RoutesOf("domain-list0")
	if len(rs) != 1 || rs[0].Target != "OpkgTun4" || rs[0].Options != "auto reject" {
		t.Fatalf("lost reject: %+v; commands=%q", rs, cmds(r))
	}
	same(t, r, before, append(untouched, "route:domain-list0")...)
}

type routeVanishing struct {
	*router
	reads int
}

func (f *routeVanishing) Read(a []string) (*ndm.Model, error) {
	f.reads++
	if f.reads == 2 {
		_ = f.m.Apply("dns-proxy no route object-group domain-list0 OpkgTun4 auto")
	}
	return f.router.Read(a)
}
func TestRoutedWriterNeverMutatesDetachedList(t *testing.T) {
	for _, vanish := range []bool{false, true} {
		r := &router{m: ndm.ParseRunning(cfg)}
		if !vanish {
			_ = r.m.Apply("dns-proxy no route object-group domain-list0 OpkgTun4 auto")
		}
		backend := &routeVanishing{router: r}
		res, err := RunRouted(backend, &journal.Journal{Dir: t.TempDir()}, Op{Kind: "add", Group: "domain-list0", Domain: "new.example.org"}, time.Now())
		if len(r.batches) != 0 || err == nil && (res == nil || res.State == "changed") {
			t.Fatalf("vanish=%v res=%+v err=%v batches=%v", vanish, res, err, r.batches)
		}
	}
}

// Guard-only retarget uses the writer's fresh route image. The ordinary
// retarget command's old no-option behavior is intentionally retained.
func TestGuardRetargetAutoAuthoritative(t *testing.T) {
	op := Op{Kind: "retarget-auto", From: "OpkgTun4", Target: "Wireguard1", Groups: []string{"domain-list0"}}
	const original = "route object-group domain-list0 OpkgTun4 auto"
	for _, tc := range []struct{ name, replacement, state string }{
		{"auto", original, "changed"},
		{"already target auto", "route object-group domain-list0 Wireguard1 auto", "unchanged"},
		{"late no option", "route object-group domain-list0 OpkgTun4", "refused"},
		{"reject", "route object-group domain-list0 OpkgTun4 reject", "refused"},
		{"auto reject", "route object-group domain-list0 OpkgTun4 auto reject", "refused"},
		{"reject auto", "route object-group domain-list0 OpkgTun4 reject auto", "refused"},
		{"unknown option", "route object-group domain-list0 OpkgTun4 future", "refused"},
		{"multiple routes", original + "\n route object-group domain-list0 Wireguard1 auto", "refused"},
		{"case alias route", original + "\n route object-group DOMAIN-LIST0 Wireguard1 auto reject", "refused"},
		{"owner moved", "route object-group domain-list0 OpkgTun9 auto", "refused"},
		{"detached", "", "refused"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &router{m: ndm.ParseRunning(strings.Replace(cfg, original, tc.replacement, 1))}
			before := r.m.Clone()
			res, e := Run(r, &journal.Journal{Dir: t.TempDir()}, op, time.Unix(1000, 0))
			if e != nil || res.State != tc.state {
				t.Fatalf("expected %s: result=%+v err=%v cmds=%q", tc.state, res, e, cmds(r))
			}
			if tc.state == "changed" {
				rs := r.m.RoutesOf("domain-list0")
				if len(rs) != 1 || rs[0].Target != "Wireguard1" || rs[0].Options != "auto" {
					t.Fatalf("wrong result route: %+v", rs)
				}
			} else {
				if len(r.batches) != 0 {
					t.Fatal("HOLD/unchanged issued native command", cmds(r))
				}
				same(t, r, before, "route:domain-list0")
			}
			same(t, r, before, append(untouched, "group:domain-list0", "route:domain-list5")...)
		})
	}
	t.Run("case alias group", func(t *testing.T) {
		r := &router{m: ndm.ParseRunning(cfg + "\nobject-group fqdn DOMAIN-LIST0\n include other.test\n!\n")}
		res, e := Run(r, &journal.Journal{Dir: t.TempDir()}, op, time.Unix(1000, 0))
		if e != nil || res.State != "refused" || len(r.batches) != 0 {
			t.Fatalf("alias accepted %+v %v", res, e)
		}
	})
	for _, groups := range [][]string{{"AdaptiveAuto"}, {"domain-list0", "domain-list5"}} {
		r := &router{m: ndm.ParseRunning(cfg)}
		q := op
		q.Groups = groups
		res, e := Run(r, &journal.Journal{Dir: t.TempDir()}, q, time.Unix(1000, 0))
		if e != nil || res.State != "refused" || len(r.batches) != 0 {
			t.Fatalf("guard scope broadened: %+v %v", res, e)
		}
	}
	t.Run("unread routes or groups", func(t *testing.T) {
		for _, area := range []string{"routes", "groups"} {
			r := &router{m: ndm.ParseRunning(cfg)}
			r.m.Read[area] = false
			res, e := Run(r, &journal.Journal{Dir: t.TempDir()}, op, time.Unix(1000, 0))
			if e != nil || res.State != "refused" || len(r.batches) != 0 {
				t.Fatalf("incomplete %s accepted: %+v %v", area, res, e)
			}
		}
	})
	t.Run("old retarget no option unchanged behavior", func(t *testing.T) {
		r := &router{m: ndm.ParseRunning(strings.Replace(cfg, original, "route object-group domain-list0 OpkgTun4", 1))}
		old := op
		old.Kind = "retarget"
		res, e := Run(r, &journal.Journal{Dir: t.TempDir()}, old, time.Unix(1000, 0))
		rs := r.m.RoutesOf("domain-list0")
		if e != nil || res.State != "changed" || len(rs) != 1 || rs[0].Target != "Wireguard1" || rs[0].Options != "" {
			t.Fatalf("legacy retarget behavior changed: %+v %v route=%v", res, e, rs)
		}
	})
}

type guardLateImage struct {
	*router
	reads int
	next  *ndm.Model
}

func (r *guardLateImage) Read(_ []string) (*ndm.Model, error) {
	r.reads++
	if r.reads == 2 {
		r.m = r.next.Clone()
	}
	return r.m.Clone(), nil
}
func TestGuardRetargetAutoBeforeSend(t *testing.T) {
	const row = "route object-group domain-list0 OpkgTun4 auto"
	for _, tc := range []struct{ name, late string }{
		{"removed auto", strings.Replace(cfg, row, "route object-group domain-list0 OpkgTun4", 1)},
		{"added reject", strings.Replace(cfg, row, row+" reject", 1)},
		{"owner moved", strings.Replace(cfg, row, "route object-group domain-list0 OpkgTun9 auto", 1)},
		{"case alias route", strings.Replace(cfg, row, row+"\n route object-group DOMAIN-LIST0 Wireguard1 auto reject", 1)},
		{"case alias group", cfg + "\nobject-group fqdn DOMAIN-LIST0\n include protected.test\n!\n"},
		{"owner membership edit", strings.Replace(cfg, "include t.me", "include owner-new.example", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &guardLateImage{router: &router{m: ndm.ParseRunning(cfg)}, next: ndm.ParseRunning(tc.late)}
			res, e := Run(r, &journal.Journal{Dir: t.TempDir()}, Op{Kind: "retarget-auto", From: "OpkgTun4", Target: "Wireguard1", Groups: []string{"domain-list0"}}, time.Unix(1000, 0))
			if e != nil || res.State != "failed" || r.reads != 2 || len(r.batches) != 0 {
				t.Fatalf("late owner change not refused before send: %+v %v reads=%d cmds=%q", res, e, r.reads, cmds(r.router))
			}
		})
	}
}
