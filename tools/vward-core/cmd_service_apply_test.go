package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/adaptive"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/own"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/rci"
)

type serviceTestRouter struct {
	model *ndm.Model
	fail  bool
	sends int
}

func (r *serviceTestRouter) Read([]string) (*ndm.Model, error) {
	return r.model.Clone(), nil
}

func (r *serviceTestRouter) Send(commands []string) ([]rci.Result, error) {
	r.sends++
	if r.fail {
		return nil, fmt.Errorf("fixture refused write")
	}
	out := make([]rci.Result, len(commands))
	for i, cmd := range commands {
		if cmd != "system configuration save" {
			if err := r.model.Apply(cmd); err != nil {
				return nil, err
			}
		}
		out[i] = rci.Result{Status: "ok"}
	}
	return out, nil
}

func TestRuntimeServiceTransitions(t *testing.T) {
	const service = "video.example.com"
	index, err := adaptive.NewServiceCatalog([]adaptive.CatalogService{{ID: service, Domains: []string{service, "media.example.com"}}})
	if err != nil {
		t.Fatal(err)
	}
	inputs := &serviceInputs{catalog: index, byID: map[string]adaptive.ServicePolicyInput{
		service: {Service: service, Dependencies: []adaptive.ServiceDependency{
			{Host: service, Required: true}, {Host: "media.example.com", Required: true},
		}},
	}}
	router := &serviceTestRouter{model: ndm.ParseRunning("interface OpkgTun0\n!\nobject-group fqdn foreign\n include untouched.example.com\n!\n")}
	j := &journal.Journal{Dir: t.TempDir()}
	etc := t.TempDir()
	paths := own.Paths{Etc: t.TempDir()}
	discover := serviceOperation{Kind: "discover", Service: service, Tunnel: "opkgtun0", Observed: adaptive.Result{
		Host: service, Outcome: adaptive.Add, ServiceEvidence: adaptive.ServiceEvidence{
			Direct: adaptive.ProbeResult{Verdict: adaptive.Blocked, Why: "http 451"},
			VPN:    adaptive.ProbeResult{Verdict: adaptive.Open, Why: "http 200"},
		},
	}}
	run := func(id string, op serviceOperation, verified bool) error {
		return applyServiceOperation(router, j, id, inputs, paths, etc, op, verified)
	}
	if err := run("unverified", discover, false); err == nil || router.sends != 0 {
		t.Fatalf("unverified firmware performed a write: %v", err)
	}
	mode := filepath.Join(etc, "adaptive-per-domain.on")
	if err := os.WriteFile(mode, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run("legacy", discover, true); err == nil || router.sends != 0 {
		t.Fatalf("grouped write in per-domain mode: %v", err)
	}
	if err := os.Remove(mode); err != nil {
		t.Fatal(err)
	}
	if err := run("vpn", discover, true); err != nil {
		t.Fatal(err)
	}
	group := adaptive.ServiceRouteGroup(service)
	if g := router.model.Groups[group]; g == nil || len(g.Include) != 2 || len(router.model.RoutesOf(group)) != 1 {
		t.Fatalf("incomplete VPN group: %+v", g)
	}
	record, err := adaptive.RecoverServiceRouteOwnership(j, router.model, service)
	if err != nil || record == nil {
		t.Fatalf("missing ownership: %+v %v", record, err)
	}
	returnWAN := serviceOperation{Kind: "return", Service: service, Image: &record.Image}
	before := router.sends
	delete(router.model.Read, "nameservers")
	if err := run("incomplete", returnWAN, true); err == nil || router.sends != before {
		t.Fatalf("incomplete read allowed withdrawal: %v", err)
	}
	router.model.Read["nameservers"] = true
	disabled := filepath.Join(etc, "adaptive.disabled")
	if err := os.WriteFile(disabled, []byte("owner choice"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run("disabled", returnWAN, true); err == nil || router.sends != before {
		t.Fatalf("previous owner opt-out was ignored: %v", err)
	}
	if err := os.Remove(disabled); err != nil {
		t.Fatal(err)
	}
	router.fail = true
	if err := run("refused", returnWAN, true); err == nil || len(router.model.RoutesOf(group)) != 1 {
		t.Fatalf("failed withdrawal lost the route: %v", err)
	}
	router.fail = false
	if err := run("wan", returnWAN, true); err != nil {
		t.Fatal(err)
	}
	if g := router.model.Groups[group]; g == nil || len(g.Include) != 0 || len(router.model.RoutesOf(group)) != 0 {
		t.Fatalf("withdrawal should retain an empty owned group: %+v", g)
	}
	if err := run("vpn-again", discover, true); err != nil {
		t.Fatal(err)
	}
	record, err = adaptive.RecoverServiceRouteOwnership(j, router.model, service)
	if err != nil || record == nil {
		t.Fatalf("missing ownership after reentry: %+v %v", record, err)
	}
	if err := os.WriteFile(mode, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run("withdraw", serviceOperation{Kind: "withdraw", Service: service, Image: &record.Image}, true); err != nil {
		t.Fatal(err)
	}
	if len(router.model.RoutesOf(group)) != 0 ||
		!strings.Contains(strings.Join(router.model.Groups["foreign"].Include, "\n"), "untouched.example.com") {
		t.Fatal("legacy mode retained the group route or changed a foreign rule")
	}
}

func TestSelectedServicePreservesManualExclusionsAndRequiresCoverage(t *testing.T) {
	const service = "video.example.com"
	const required = "api.media.video.example.com"
	const tunnel = "OpkgTun0"
	index, err := adaptive.NewServiceCatalog([]adaptive.CatalogService{{ID: service, Domains: []string{service}}})
	if err != nil {
		t.Fatal(err)
	}
	inputs := &serviceInputs{catalog: index, byID: map[string]adaptive.ServicePolicyInput{
		service: {Service: service, Dependencies: []adaptive.ServiceDependency{{Host: required, Required: true}}},
	}}
	for _, tc := range []struct {
		name      string
		exclusion string
		covered   bool
	}{
		{name: "unrelated exclusion", exclusion: "ads.video.example.com", covered: true},
		{name: "exact exclusion", exclusion: required},
		{name: "parent exclusion", exclusion: "media.video.example.com"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := ndm.ParseRunning(fmt.Sprintf("interface %s\n!\nobject-group fqdn Video\n include %s\n exclude %s\n!\ndns-proxy\n route object-group Video %s auto reject\n!\n", tunnel, service, tc.exclusion, tunnel))
			router := &serviceTestRouter{model: model}
			paths := own.Paths{Etc: t.TempDir()}
			if err := os.MkdirAll(filepath.Join(paths.Etc, "services/owned"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(paths.Etc, "services/enabled.tsv"), []byte(service+"\tVideo\t"+tunnel+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			signature, ok := model.Signature("Video")
			if !ok {
				t.Fatal("fixture group missing")
			}
			if err := os.WriteFile(filepath.Join(paths.Etc, "services/owned/Video"), []byte(signature), 0o600); err != nil {
				t.Fatal(err)
			}
			route := model.Fingerprint("route:Video")
			request := serviceOperation{Kind: "selected", Service: service, Tunnel: tunnel}
			err := applyServiceOperation(router, &journal.Journal{Dir: t.TempDir()}, "selected", inputs, paths, paths.Etc, request, true)
			if tc.covered && err != nil {
				t.Fatalf("unrelated exclusion blocked a covered service: %v", err)
			}
			if !tc.covered && (err == nil || !strings.Contains(err.Error(), "explicitly excludes "+tc.exclusion)) {
				t.Errorf("excluded required dependency reported as covered: %v", err)
			}
			current, _ := router.model.Signature("Video")
			if router.sends != 0 || current != signature || router.model.Fingerprint("route:Video") != route {
				t.Fatal("selected group verification changed the manual exclusion or route")
			}
		})
	}
}

func TestExclusiveEvidenceIsBoundToFirmwareAndTunnel(t *testing.T) {
	file := filepath.Join(t.TempDir(), "service-exclusive.sha256")
	version := func() ([]byte, error) { return []byte("firmware"), nil }
	b, _ := version()
	if err := os.WriteFile(file, []byte(fmt.Sprintf("global-default-auto-reject-v1 %x opkgtun0\n", sha256.Sum256(b))), 0o600); err != nil {
		t.Fatal(err)
	}
	if !serviceExclusiveVerified(version, file, "OpkgTun0") || serviceExclusiveVerified(version, file, "OpkgTun1") ||
		serviceExclusiveVerified(func() ([]byte, error) { return []byte("changed firmware"), nil }, file, "OpkgTun0") {
		t.Fatal("Exclusive evidence did not match the firmware and tunnel")
	}
}

func TestExistingServiceScopeReadback(t *testing.T) {
	const service = "video.example.com"
	const group = "OwnerVideo"
	const tunnel = "OpkgTun0"
	index, err := adaptive.NewServiceCatalog([]adaptive.CatalogService{
		{ID: service, Domains: []string{service, "media.example.com"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	inputs := &serviceInputs{catalog: index, byID: map[string]adaptive.ServicePolicyInput{
		service: {Service: service, Dependencies: []adaptive.ServiceDependency{
			{Host: service, Required: true}, {Host: "media.example.com", Required: true},
		}},
	}}
	for _, mode := range []string{"changed route", "incomplete readback"} {
		t.Run(mode, func(t *testing.T) {
			r := &memberTestRouter{serviceTestRouter: serviceTestRouter{model: ndm.ParseRunning(
				"interface OpkgTun0\n!\nobject-group fqdn OwnerVideo\n include video.example.com\n!\ndns-proxy\n route object-group OwnerVideo OpkgTun0 auto reject\n!\n",
			)}}
			before := r.model.Fingerprint("group:" + group)
			r.onRead = func(read int, model *ndm.Model) {
				if read != 3 {
					return
				}
				if mode == "incomplete readback" {
					delete(model.Read, "routes")
					return
				}
				if err := model.Apply("dns-proxy no route object-group " + group + " " + tunnel); err != nil {
					t.Fatal(err)
				}
			}
			paths := own.Paths{Etc: t.TempDir()}
			j := &journal.Journal{Dir: t.TempDir()}
			request := serviceOperation{Kind: "discover", Service: service, Tunnel: tunnel, Observed: adaptive.Result{
				Host: "media.example.com", Outcome: adaptive.Add, ServiceEvidence: adaptive.ServiceEvidence{
					Direct: adaptive.ProbeResult{Verdict: adaptive.Blocked, Why: "http 451"},
					VPN:    adaptive.ProbeResult{Verdict: adaptive.Open, Why: "http 200"},
				},
			}}
			err := applyServiceOperation(r, j, "readback", inputs, paths, paths.Etc, request, true)
			if mode == "incomplete readback" {
				if err == nil || !strings.Contains(err.Error(), "no read after the batch") || r.sends != 1 || j.Gate() == nil {
					t.Fatalf("incomplete readback permitted a save or retry: %v, sends=%d", err, r.sends)
				}
			} else if err == nil || !strings.Contains(err.Error(), "compensated") ||
				len(r.model.RoutesOf(group)) != 0 || r.model.Fingerprint("group:"+group) != before {
				t.Fatalf("compensation failed to preserve the owner's route change: %v", err)
			}
		})
	}
}

func TestPreviouslyStagedServiceRoute(t *testing.T) {
	const service = "video.example.com"
	const media = "media.example.com"
	const tunnel = "OpkgTun0"
	index, err := adaptive.NewServiceCatalog([]adaptive.CatalogService{{ID: service, Domains: []string{service, media}}})
	if err != nil {
		t.Fatal(err)
	}
	inputs := &serviceInputs{catalog: index, byID: map[string]adaptive.ServicePolicyInput{
		service: {Service: service, Dependencies: []adaptive.ServiceDependency{
			{Host: service, Required: true}, {Host: media, Required: true},
		}},
	}}
	for _, ownerEdit := range []bool{false, true} {
		r := &serviceTestRouter{model: ndm.ParseRunning("interface OpkgTun0\n!\n")}
		paths := own.Paths{Etc: t.TempDir()}
		j := &journal.Journal{Dir: t.TempDir()}
		request := serviceOperation{Kind: "member", Service: service, Tunnel: tunnel, Observed: adaptive.Result{
			Host: media, Outcome: adaptive.Add, ServiceEvidence: adaptive.ServiceEvidence{
				Direct: adaptive.ProbeResult{Verdict: adaptive.Blocked, Why: "http 451"},
				VPN:    adaptive.ProbeResult{Verdict: adaptive.Open, Why: "http 200"},
			},
		}}
		staged, err := applyServiceMember(r, j, "member-01", index, paths, paths.Etc, request)
		if err != nil || !staged.Create {
			t.Fatalf("stage %v: %+v %v", ownerEdit, staged, err)
		}
		// Read a complete configuration as the real writer does after a
		// restart. The in-memory Apply model doesn't track text references.
		r.model = ndm.ParseRunning(fmt.Sprintf("interface %s\n!\nobject-group fqdn %s\n description %s\n include %s\n!\n",
			tunnel, staged.Group, r.model.Groups[staged.Group].Description, media))
		if ownerEdit {
			if err := r.model.Apply("object-group fqdn " + staged.Group + " include private.example.net"); err != nil {
				t.Fatal(err)
			}
		}
		request.Kind = "discover"
		err = applyServiceOperation(r, j, "activate", inputs, paths, paths.Etc, request, true)
		if ownerEdit {
			if err == nil || len(r.model.RoutesOf(staged.Group)) != 0 || r.sends != 2 {
				t.Fatalf("claimed an edited staged group: %v", err)
			}
			continue
		}
		if err != nil || len(r.model.RoutesOf(staged.Group)) != 1 || len(r.model.Groups[staged.Group].Include) != 2 {
			t.Fatalf("did not activate the staged group in place: %v", err)
		}
	}
}

func TestNightlyKeepsLearnedDependencyWithoutBinding(t *testing.T) {
	const service = "video.example.com"
	const media = "media.example.com"
	const login = "login.example.net"
	const tunnel = "OpkgTun0"
	index, err := adaptive.NewServiceCatalog([]adaptive.CatalogService{
		{ID: service, Domains: []string{service, media, login}},
	})
	if err != nil {
		t.Fatal(err)
	}
	input := adaptive.ServicePolicyInput{
		Service: service, Dependencies: []adaptive.ServiceDependency{
			{Host: service, Required: true, ProbePath: "/feed"},
			{Host: media, Required: true, ProbePath: "/media"},
		},
	}
	inputs := &serviceInputs{catalog: index, byID: map[string]adaptive.ServicePolicyInput{service: input}}
	r := &serviceTestRouter{model: ndm.ParseRunning("interface OpkgTun0\n!\n")}
	paths := own.Paths{Etc: t.TempDir()}
	j := &journal.Journal{Dir: t.TempDir()}
	request := serviceOperation{Kind: "discover", Service: service, Tunnel: tunnel, Observed: adaptive.Result{
		Host: media, Outcome: adaptive.Add, ServiceEvidence: adaptive.ServiceEvidence{
			Direct: adaptive.ProbeResult{Verdict: adaptive.Blocked, Why: "http 451"},
			VPN:    adaptive.ProbeResult{Verdict: adaptive.Open, Why: "http 200"},
		},
	}}
	if err := applyServiceOperation(r, j, "discovered", inputs, paths, paths.Etc, request, true); err != nil {
		t.Fatal(err)
	}
	request.Kind, request.Observed.Host = "member", login
	if _, err := applyServiceMember(r, j, "member-01", index, paths, paths.Etc, request); err != nil {
		t.Fatal(err)
	}
	record, err := adaptive.RecoverServiceRouteOwnership(j, r.model, service)
	if err != nil || record == nil {
		t.Fatalf("read updated ownership: %+v %v", record, err)
	}
	nightly := newServiceRecoveryRounds(inputs)
	if len(nightly.recoverable(j, r.model)) != 0 {
		t.Fatal("nightly selected a group with an unbound learned dependency")
	}
	request.Kind, request.Image = "return", &record.Image
	sends := r.sends
	if err := applyServiceOperation(r, j, "return-small-scope", inputs, paths, paths.Etc, request, true); err == nil ||
		!strings.Contains(err.Error(), login) || r.sends != sends {
		t.Fatalf("older bindings allowed removal of a learned dependency: %v, sends %d -> %d", err, sends, r.sends)
	}

	input.Dependencies = append(input.Dependencies, adaptive.ServiceDependency{Host: login, Required: true, ProbePath: "/login"})
	inputs.byID[service] = input
	if _, ok := nightly.recoverable(j, r.model)[service]; !ok {
		t.Fatal("nightly skipped a group with full bindings")
	}
	if err := applyServiceOperation(r, j, "return-full-scope", inputs, paths, paths.Etc, request, true); err != nil {
		t.Fatalf("known full scope did not permit a confirmed return: %v", err)
	}
}

func TestDispatchServiceDeferralIsTypedAndDoesNotExposeRawOutput(t *testing.T) {
	for _, tt := range []struct {
		name, output, reason string
		code                 int
	}{
		{"valid", "diagnostic fixture-private\nVWARD_SERVICE_GATE=route_lock_unavailable\n", "route_lock_unavailable", 75},
		{"old-launcher", "diagnostic fixture-private\n", "unknown", 75},
		{"unknown", "VWARD_SERVICE_GATE=private\n", "unknown", 75},
		{"duplicate", "VWARD_SERVICE_GATE=route_lock_unavailable\nVWARD_SERVICE_GATE=update_in_progress\n", "unknown", 75},
		{"fake-prefix", "prefix VWARD_SERVICE_GATE=route_lock_unavailable\n", "unknown", 75},
		{"hard-failure", "VWARD_SERVICE_GATE=route_lock_unavailable\n", "", 1},
		{"covered", "group=test host=cdn.example.test result=covered\n", "", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "entry")
			if err := os.WriteFile(path, []byte(fmt.Sprintf("test \"$1\" = core-service-apply || exit 64\nprintf '%%s' '%s' >&2\nexit %d\n", tt.output, tt.code)), 0o600); err != nil {
				t.Fatal(err)
			}
			out, err := dispatchServiceOperationOutput(path, serviceOperation{Kind: "member", Service: "example.test"})
			var exit *exec.ExitError
			if tt.code != 0 && (!errors.As(err, &exit) || exit.ExitCode() != tt.code) {
				t.Fatalf("service call did not preserve exit %d: %v", tt.code, err)
			}
			if tt.code == 0 && (err != nil || !strings.HasSuffix(out, "result=covered")) {
				t.Fatalf("ordinary success changed: %q, %v", out, err)
			}
			if tt.code == 75 && (out != "" || strings.Contains(err.Error(), "fixture-private") || strings.Contains(err.Error(), "VWARD_SERVICE_GATE=") || !strings.HasSuffix(err.Error(), "reason="+tt.reason)) {
				t.Fatalf("deferral must record only its safe reason: output=%q error=%v", out, err)
			}
		})
	}
}

func TestKeenetic51GlobalExclusiveRejectsLegacyProof(t *testing.T) {
	file := filepath.Join(t.TempDir(), "service-exclusive.sha256")
	const tunnel = "OpkgTun0"
	version := func() ([]byte, error) { return []byte("firmware"), nil }
	b, _ := version()
	// The old marker was for a different syntax and did not declare the scope.
	if err := os.WriteFile(file, []byte(fmt.Sprintf("%x opkgtun0\n", sha256.Sum256(b))), 0o600); err != nil {
		t.Fatal(err)
	}
	if serviceExclusiveVerified(version, file, tunnel) {
		t.Fatal("legacy proof must not authorize the global auto-reject path")
	}
}
