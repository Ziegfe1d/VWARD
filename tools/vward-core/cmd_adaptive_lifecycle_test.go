package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/adaptive"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/domainlab"
	lc "github.com/Ziegfe1d/VWARD/tools/vward-core/internal/domainlifecycle"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
)

type lifecycleTestCapture struct{ ctx context.Context }

func (c lifecycleTestCapture) Next([]byte) (string, error) {
	<-c.ctx.Done()
	return "", nil
}
func (lifecycleTestCapture) Close() {}

func TestAdaptiveLifecycleDefaultDoesNotWriteOrScan(t *testing.T) {
	t.Run("observe", func(t *testing.T) { checkDefaultNativeObservation(t, false, "netflix.com", "1") })
	t.Run("apply", func(t *testing.T) { checkDefaultNativeObservation(t, true, "netflix.com", "1") })
	t.Run("ambiguous_real_meta_catalog", func(t *testing.T) { checkDefaultNativeObservation(t, true, "facebook.com", "0") })
}
func checkDefaultNativeObservation(t *testing.T, apply bool, other, mixed string) {
	var posts, full, narrow atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var result any
		switch {
		case r.Method != "GET":
			posts.Add(1)
			http.Error(w, "unexpected write", http.StatusBadRequest)
			return
		case r.URL.Path == "/rci/object-group/fqdn":
			narrow.Add(1)
			result = map[string]any{"AdaptiveAuto": map[string]any{"include": []string{"legacy.example.org"}}, "ManualByOwner": map[string]any{"include": []string{"youtube.com", other}, "exclude": []string{"owner-excluded.example.org"}}}
		case r.URL.Path == "/rci/dns-proxy":
			result = map[string]any{"route": []any{map[string]any{"object-group": "AdaptiveAuto", "interface": "Wireguard0", "auto": true}}}
		default:
			full.Add(1)
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(result)
	}))
	defer s.Close()
	dir := t.TempDir()
	f := &adaptiveFlags{
		apply: apply, lan: "br-test", wan: "GigabitEthernet1", tunDev: "Wireguard0", group: "AdaptiveAuto",
		rciAddr: strings.TrimPrefix(s.URL, "http://"), logPath: filepath.Join(dir, "worker.log"),
		jdir: filepath.Join(dir, "journal"), ownedPath: filepath.Join(dir, "owned"),
		serviceCatalog: "../../components/console/data/services-catalog.json",
		batch:          time.Hour, refresh: 25 * time.Millisecond, saveEvery: time.Hour, timeout: time.Second,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 160*time.Millisecond)
	defer cancel()
	err := runAdaptiveWorker(ctx, f, func() (dnsCapture, error) { return lifecycleTestCapture{ctx}, nil }, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(f.logPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(b), "|DOMAIN_LIST_LIFECYCLE_HELD|-|reason=saved_and_reference_inventory_unverified live_groups=2 live_include=3 live_exclude=1 live_routes=1 mixed_service_groups="+mixed+" complete_references=0 saved_verified=0 write_authorized=0") != 1 || strings.Contains(string(b), "ManualByOwner") ||
		posts.Load() != 0 || full.Load() != 0 || narrow.Load() < 3 {
		t.Fatalf("default post=%d full=%d narrow=%d log=%s", posts.Load(), full.Load(), narrow.Load(), b)
	}
}

const lifecycleFixtureRaw = "interface Wireguard0\n!\ninterface GigabitEthernet1\n!\n" +
	"object-group fqdn LegacyYouTube\n include youtube.com\n include googlevideo.com\n include facebook.com\n!\n" +
	"object-group fqdn ExistingFacebook\n include api.facebook.com\n!\n" +
	"object-group fqdn OldManual\n include retired.example.org\n!\n" +
	"object-group fqdn AdaptiveAuto\n include legacy.example.org\n!\n" +
	"dns-proxy\n route object-group LegacyYouTube Wireguard0 auto\n route object-group ExistingFacebook Wireguard0 auto\n" +
	" route object-group AdaptiveAuto Wireguard0 auto\n https upstream https://resolver.example/dns-query\n!\n" +
	"ip name-server 192.0.2.1\nip route 198.51.100.0 255.255.255.0 Wireguard0\n!\n"

type lifecycleFixture struct {
	state, request, fault            string
	collected                        time.Time
	calls, applies, recovers         int
	applyDelay                       time.Duration
	stopAfterInventory               func()
	unavailable, changed, changedDNS bool
}

func lifecycleFixtureImage() lc.State {
	return lc.State{
		Format: lc.Format, Complete: true, CatalogComplete: true, Generation: "fixture-01",
		BaseRunning: lifecycleFixtureRaw, BaseSaved: lifecycleFixtureRaw,
		Bindings: map[string]string{"LegacyYouTube": "youtube", "ExistingFacebook": "facebook"},
		Catalog: []adaptive.CatalogService{
			{ID: "youtube", Domains: []string{"youtube.com", "googlevideo.com", "youtubei.googleapis.com"}},
			{ID: "facebook", Domains: []string{"facebook.com", "api.facebook.com"}},
		},
		Policies: map[string]lc.Policy{
			"youtube":  {Mode: "auto", Target: "Wireguard0", Provider: "GigabitEthernet1", Required: []string{"youtube.com", "googlevideo.com"}},
			"facebook": {Mode: "vpn", Target: "Wireguard0", Required: []string{"facebook.com", "api.facebook.com"}},
		},
	}
}

func lifeReadState(path string) (lc.State, error) {
	var image lc.State
	b, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(b, &image)
	}
	return image, err
}

func lifeWriteJSON(t *testing.T, path string, value any) {
	t.Helper()
	b, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
}

func (f *lifecycleFixture) Inventory(_ context.Context) (lifecycleInventory, bool) {
	f.calls++
	if f.stopAfterInventory != nil {
		f.stopAfterInventory()
	}
	if f.unavailable {
		return lifecycleInventory{}, false
	}
	image, err := lifeReadState(f.state)
	if err != nil {
		return lifecycleInventory{}, false
	}
	b, err := os.ReadFile(f.request)
	if err != nil {
		return lifecycleInventory{}, false
	}
	var req lc.Request
	if json.Unmarshal(b, &req) != nil {
		return lifecycleInventory{}, false
	}
	_, err = os.Stat(f.state + ".pending")
	return lifecycleInventory{image: image, request: req, collected: f.collected, pending: err == nil}, true
}
func (f *lifecycleFixture) ApplyFixture(_ context.Context, seal string) lc.Result {
	f.applies++
	time.Sleep(f.applyDelay) // emulate a busy fixture/runner during a verified save
	args := []string{"apply", f.state, f.request, seal}
	if f.fault != "" {
		args = append(args, f.fault)
	}
	v, _ := domainlab.Process(args)
	return v.(lc.Result)
}
func (f *lifecycleFixture) RecoverFixture(_ context.Context) lc.Result {
	f.recovers++
	v, _ := domainlab.Process([]string{"recover", f.state})
	return v.(lc.Result)
}
func lifeRCI(t *testing.T, x *lifecycleFixture) (*httptest.Server, *atomic.Int32, *atomic.Int32) {
	var posts, full atomic.Int32
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != "GET" {
			posts.Add(1)
			http.Error(w, "unexpected native write", 400)
			return
		}
		state, err := lifeReadState(x.state)
		if err != nil {
			http.Error(w, "fixture read", 500)
			return
		}
		run, _, err := lc.Views(state)
		if err != nil {
			http.Error(w, "fixture projection", 500)
			return
		}
		switch req.URL.Path {
		case "/rci/object-group/fqdn":
			groups := map[string]any{}
			for g, v := range run.Groups {
				row := map[string]any{}
				if len(v.Include) > 0 {
					row["include"] = v.Include
				}
				if len(v.Exclude) > 0 {
					row["exclude"] = v.Exclude
				}
				groups[g] = row
			}
			if x.changed {
				groups["OtherNative"] = map[string]any{}
			}
			_ = json.NewEncoder(w).Encode(groups)
		case "/rci/dns-proxy":
			routes := []map[string]any{}
			for _, r := range run.Routes {
				routes = append(routes, map[string]any{"object-group": r.Group, "interface": r.Target, "auto": r.Options == "auto"})
			}
			ups := []any{}
			for _, ref := range run.DoH {
				url := ref.URL
				if x.changedDNS {
					url = "https://different.example/dns-query"
				}
				ups = append(ups, map[string]string{"url": url, "domain": ref.Domain, "on": ref.Iface})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"route": routes, "https": map[string]any{"upstream": ups}})
		default:
			full.Add(1)
			http.NotFound(w, req)
		}
	})), &posts, &full
}

func lifeWorker(t *testing.T, x *lifecycleFixture, apply, legacy bool, refresh time.Duration) string {
	t.Helper()
	s, posts, full := lifeRCI(t, x)
	defer s.Close()
	dir := t.TempDir()
	f := &adaptiveFlags{
		lan: "br-test", wan: "GigabitEthernet1", tunDev: "Wireguard0", group: "AdaptiveAuto",
		rciAddr: strings.TrimPrefix(s.URL, "http://"), logPath: filepath.Join(dir, "worker.log"),
		jdir: filepath.Join(dir, "journal"), ownedPath: filepath.Join(dir, "owned"),
		serviceCatalog: "../../components/console/data/services-catalog.json",
		apply:          apply, batch: time.Hour, refresh: refresh, saveEvery: time.Hour, timeout: time.Second,
	}
	if legacy {
		f.perDomainIf = filepath.Join(dir, "legacy")
		lifeWriteJSON(t, f.perDomainIf, true)
	}
	// A deadline is a watchdog, not the condition for completing the test.
	// The initial lifecycle finishes before capture opens. In the repeated case
	// the third inventory proves the first two cycles have finished without
	// cancelling the cycle whose idempotency is being tested.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	defer func() { x.stopAfterInventory = nil }()
	repeat := refresh < time.Hour
	startCalls := x.calls
	if repeat {
		x.stopAfterInventory = func() {
			if x.calls >= startCalls+3 {
				cancel()
			}
		}
	}
	err := runAdaptiveWorker(ctx, f, func() (dnsCapture, error) {
		if !repeat {
			cancel()
		}
		return lifecycleTestCapture{ctx}, nil
	}, x)
	if ctx.Err() == context.DeadlineExceeded {
		t.Fatal("lifecycle fixture watchdog expired")
	}
	if err != nil {
		t.Fatal(err)
	}
	if posts.Load() != 0 || full.Load() != 0 {
		t.Fatalf("new worker used native writes or full reads: POST=%d FULL=%d", posts.Load(), full.Load())
	}
	log, err := os.ReadFile(f.logPath)
	if err != nil {
		t.Fatal(err)
	}
	return string(log)
}

func lifeState(t *testing.T, x *lifecycleFixture) (run, saved *ndm.Model, original lc.State) {
	t.Helper()
	s, err := lifeReadState(x.state)
	if err != nil {
		t.Fatal(err)
	}
	run, saved, err = lc.Views(s)
	if err != nil {
		t.Fatal(err)
	}
	return run, saved, s
}

func lifeNew(t *testing.T, image lc.State, request lc.Request) *lifecycleFixture {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	x := &lifecycleFixture{state: filepath.Join(dir, "state.json"), request: filepath.Join(dir, "request.json"), collected: time.Now()}
	lifeWriteJSON(t, x.state, image)
	lifeWriteJSON(t, x.request, request)
	return x
}

var lifeMove = lc.Request{Op: "move", Group: "LegacyYouTube", Domain: "facebook.com"}

func assertLifecycleMove(t *testing.T, x *lifecycleFixture, committed bool) {
	t.Helper()
	run, saved, _ := lifeState(t, x)
	before := ndm.ParseRunning(lifecycleFixtureRaw)
	for _, m := range []*ndm.Model{run, saved} {
		from := m.Groups["LegacyYouTube"]
		if slices.Contains(from.Include, "facebook.com") == committed || !slices.Contains(from.Include, "youtube.com") || !slices.Contains(from.Include, "googlevideo.com") {
			t.Fatalf("unexpected source %v", from.Include)
		}
		to := m.Groups["ExistingFacebook"]
		fb := 0
		for _, h := range to.Include {
			if h == "facebook.com" {
				fb++
			}
		}
		if fb > 1 || (committed && fb != 1) || !slices.Contains(to.Include, "api.facebook.com") {
			t.Fatalf("unexpected target %v", to.Include)
		}
		for _, g := range []string{"LegacyYouTube", "ExistingFacebook", "AdaptiveAuto"} {
			if !slices.Equal(m.RoutesOf(g), before.RoutesOf(g)) {
				t.Fatalf("route changed for %s", g)
			}
		}
		if m.Fingerprint("group:AdaptiveAuto") != before.Fingerprint("group:AdaptiveAuto") ||
			!reflect.DeepEqual(m.DoH, before.DoH) || !reflect.DeepEqual(m.NameServers, before.NameServers) ||
			!reflect.DeepEqual(m.IPRoutes, before.IPRoutes) {
			t.Fatal("foreign legacy/DNS/routing state changed")
		}
	}
}

func TestAdaptiveLifecycleFixtureCycle(t *testing.T) {
	t.Run("restart_holds_after_unrelated_doh_edit", func(t *testing.T) {
		x := lifeNew(t, lifecycleFixtureImage(), lifeMove)
		x.fault = "after-first-save"
		log := lifeWorker(t, x, true, false, time.Hour)
		if !strings.Contains(log, "between_verified_phases") {
			t.Fatal(log)
		}
		x.changedDNS = true
		log = lifeWorker(t, x, true, false, time.Hour)
		if !strings.Contains(log, "running_changed") || x.applies != 1 || x.recovers != 0 {
			t.Fatal(log)
		}
		assertLifecycleMove(t, x, false)
	})
	t.Run("facebook_two_saves_no_duplicate", func(t *testing.T) {
		x := lifeNew(t, lifecycleFixtureImage(), lifeMove)
		x.applyDelay = 160 * time.Millisecond
		log := lifeWorker(t, x, true, false, 30*time.Millisecond)
		if !strings.Contains(log, "DOMAIN_LIST_LIFECYCLE_COMMITTED") || x.applies != 1 || x.calls < 3 || x.recovers != 0 {
			t.Fatalf("apply=%d calls=%d recover=%d %s", x.applies, x.calls, x.recovers, log)
		}
		assertLifecycleMove(t, x, true)
	})
	t.Run("manual_prune_requires_positive_exact_proof", func(t *testing.T) {
		s := lifecycleFixtureImage()
		m, _, _ := lc.Views(s)
		proof := lc.Retirement{Generation: s.Generation, Image: lc.ProofScope(lc.ImageForRetirement(s), m, "OldManual"), Reads: []string{"independent-a", "independent-b"}, Verdict: "no_active_consumer"}
		s.Retire = map[string]lc.Retirement{"OldManual": proof, "OldManual:retired.example.org": proof}
		x := lifeNew(t, s, lc.Request{Op: "prune", Group: "OldManual"})
		log := lifeWorker(t, x, true, false, time.Hour)
		if !strings.Contains(log, "DOMAIN_LIST_LIFECYCLE_COMMITTED") || x.applies != 1 {
			t.Fatal(log)
		}
		a, b, _ := lifeState(t, x)
		if a.Groups["OldManual"] != nil || b.Groups["OldManual"] != nil {
			t.Fatal("proved unused list was not cleared and deleted")
		}
		assertLifecycleMove(t, x, false)
	})
	for _, c := range []string{"unavailable", "stale", "incomplete", "unsaved", "catalog", "routing_policy", "reference", "explicit", "legacy", "changed", "changed_dns", "observe"} {
		t.Run(c, func(t *testing.T) {
			s := lifecycleFixtureImage()
			want := ""
			request := lifeMove
			switch c {
			case "incomplete":
				s.Complete = false
				want = "incomplete_snapshot"
			case "unsaved":
				s.BaseSaved += "!\n"
				want = "unsaved_snapshot"
			case "catalog":
				s.CatalogComplete = false
				want = "catalog_unavailable"
			case "routing_policy":
				delete(s.Policies, "facebook")
				want = "unknown_target_policy"
			case "reference":
				s.References = map[string][]string{"OldManual": {"owner-policy"}}
				request = lc.Request{Op: "prune", Group: "OldManual"}
				want = "active_group_reference"
			case "explicit":
				s.Pins = map[string]bool{"facebook.com": true}
				want = "explicit_source_policy"
			case "legacy":
				want = "legacy_per_domain"
			case "unavailable":
				want = "inventory_unavailable"
			case "stale":
				want = "inventory_stale"
			case "changed", "changed_dns":
				want = "running_changed"
			case "observe":
				want = "DOMAIN_LIST_LIFECYCLE_PLANNED"
			}
			x := lifeNew(t, s, request)
			switch c {
			case "unavailable":
				x.unavailable = true
			case "stale":
				x.collected = x.collected.Add(-time.Hour)
			case "changed":
				x.changed = true
			case "changed_dns":
				x.changedDNS = true
			}
			before, _ := os.ReadFile(x.state)
			log := lifeWorker(t, x, c != "observe", c == "legacy", time.Hour)
			after, _ := os.ReadFile(x.state)
			if !strings.Contains(log, want) || x.applies != 0 || x.recovers != 0 || !bytes.Equal(before, after) {
				t.Fatalf("unexpected write/diagnostic want=%s apply=%d recover=%d %s", want, x.applies, x.recovers, log)
			}
		})
	}
}

func TestAdaptiveLifecycleFixtureRecovery(t *testing.T) {
	for _, fault := range []string{"after-first-save", "fail-save-second", "lost-ack", "lost-ack-second", "readback"} {
		t.Run(fault, func(t *testing.T) {
			x := lifeNew(t, lifecycleFixtureImage(), lifeMove)
			x.fault = fault
			log := lifeWorker(t, x, true, false, time.Hour)
			run, saved, before := lifeState(t, x)
			if x.applies != 1 {
				t.Fatalf("calls=%d %s", x.applies, log)
			}
			if fault == "after-first-save" {
				if !strings.Contains(log, "between_verified_phases") ||
					!slices.Contains(saved.Groups["ExistingFacebook"].Include, "facebook.com") ||
					!slices.Contains(run.Groups["LegacyYouTube"].Include, "facebook.com") {
					t.Fatal(log)
				}
				log = lifeWorker(t, x, true, false, time.Hour)
				if x.recovers != 1 || x.applies != 1 || !strings.Contains(log, "DOMAIN_LIST_LIFECYCLE_COMMITTED") {
					t.Fatal(log)
				}
				assertLifecycleMove(t, x, true)
				return
			}
			if fault == "fail-save-second" {
				if !strings.Contains(log, "save_failed") || len(before.Running) != 0 || len(before.Saved) != 0 {
					t.Fatal(log)
				}
				assertLifecycleMove(t, x, false)
				return
			}
			expect := "unknown_ack"
			if fault == "readback" {
				expect = "target_readback_mismatch"
			}
			if !strings.Contains(log, expect) ||
				!slices.Contains(saved.Groups["LegacyYouTube"].Include, "facebook.com") {
				t.Fatal(log)
			}
			log = lifeWorker(t, x, true, false, time.Hour)
			_, _, after := lifeState(t, x)
			if x.recovers != 1 || x.applies != 1 || !strings.Contains(log, "unknown_ack") || !reflect.DeepEqual(before, after) {
				t.Fatalf("unknowledged save retried or removed the source: %s", log)
			}
		})
	}
}

func TestAdaptiveLifecycleFixtureAllOperations(t *testing.T) {
	for _, op := range []string{"extend", "create", "retire", "auto-return"} {
		t.Run(op, func(t *testing.T) {
			s := lifecycleFixtureImage()
			request := lc.Request{}
			switch op {
			case "extend":
				s.Policies["youtube"] = lc.Policy{Mode: "auto", Target: "Wireguard0", Provider: "GigabitEthernet1", Required: []string{"youtube.com", "googlevideo.com", "youtubei.googleapis.com"}}
				request = lc.Request{Op: "ensure", Service: "youtube"}
			case "create":
				s.Catalog = append(s.Catalog, adaptive.CatalogService{ID: "chatgpt", Domains: []string{"chatgpt.com", "api.openai.com"}})
				s.Policies["chatgpt"] = lc.Policy{Mode: "vpn", Target: "Wireguard0", Required: []string{"chatgpt.com", "api.openai.com"}}
				request = lc.Request{Op: "ensure", Service: "chatgpt"}
			case "retire":
				s.BaseRunning = strings.Replace(s.BaseRunning, " include facebook.com\n!\n", " include facebook.com\n include retired-in-service.example.org\n!\n", 1)
				s.BaseSaved = s.BaseRunning
				m, _, _ := lc.Views(s)
				proof := lc.Retirement{Generation: s.Generation, Image: lc.ProofScope(lc.ImageForRetirement(s), m, "LegacyYouTube"), Reads: []string{"independent-a", "independent-b"}, Verdict: "no_active_consumer"}
				s.Retire = map[string]lc.Retirement{"LegacyYouTube:retired-in-service.example.org": proof}
				request = lc.Request{Op: "retire", Group: "LegacyYouTube", Domain: "retired-in-service.example.org"}
			case "auto-return":
				s.BaseRunning = strings.Replace(s.BaseRunning, " include facebook.com\n!\n", "!\n", 1)
				s.BaseSaved = s.BaseRunning
				s.ObservedAt = 1800
				policy := s.Policies["youtube"]
				policy.Checks = map[string][]lc.Observation{}
				for _, h := range policy.Required {
					for _, at := range []int64{1200, 1440, 1680} {
						policy.Checks[h] = append(policy.Checks[h], lc.Observation{Generation: s.Generation, Path: policy.Provider,
							Result: "https_ok", At: at, Verified: true})
					}
				}
				s.Policies["youtube"] = policy
				request = lc.Request{Op: "auto-return", Service: "youtube"}
			}
			x := lifeNew(t, s, request)
			log := lifeWorker(t, x, true, false, time.Hour)
			if !strings.Contains(log, "DOMAIN_LIST_LIFECYCLE_COMMITTED") || x.applies != 1 {
				t.Fatal(log)
			}
			run, saved, _ := lifeState(t, x)
			before := ndm.ParseRunning(s.BaseRunning)
			for _, m := range []*ndm.Model{run, saved} {
				if !reflect.DeepEqual(m.DoH, before.DoH) || !reflect.DeepEqual(m.NameServers, before.NameServers) ||
					!reflect.DeepEqual(m.IPRoutes, before.IPRoutes) || m.Fingerprint("group:AdaptiveAuto") != before.Fingerprint("group:AdaptiveAuto") {
					t.Fatalf("%s changed foreign state", op)
				}
				switch op {
				case "extend":
					if !slices.Contains(m.Groups["LegacyYouTube"].Include, "youtubei.googleapis.com") || !slices.Equal(m.Routes, before.Routes) {
						t.Fatal("did not preserve route and supplement existing list")
					}
				case "create":
					g := adaptive.ServiceRouteGroup("chatgpt")
					if m.Groups[g] == nil || m.Groups["AdaptiveAuto"] == nil ||
						!slices.Contains(m.Groups[g].Include, "api.openai.com") || len(m.RoutesOf(g)) != 1 || m.RoutesOf(g)[0].Target != "Wireguard0" {
						t.Fatal("dedicated list unavailable")
					}
				case "retire":
					if slices.Contains(m.Groups["LegacyYouTube"].Include, "retired-in-service.example.org") ||
						!slices.Contains(m.Groups["LegacyYouTube"].Include, "youtube.com") || !slices.Equal(m.Routes, before.Routes) {
						t.Fatal("retirement damaged active scope")
					}
				case "auto-return":
					for _, h := range s.Policies["youtube"].Required {
						got, result := lc.Scope(m, h)
						if got != "GigabitEthernet1" || result != "agreed" {
							t.Fatalf("service split: %s %s %s", h, got, result)
						}
					}
					if !slices.Equal(m.RoutesOf("ExistingFacebook"), before.RoutesOf("ExistingFacebook")) {
						t.Fatal("unrelated VPN changed")
					}
				}
			}
		})
	}
}
