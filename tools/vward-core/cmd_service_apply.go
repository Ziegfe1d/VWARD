package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	lc "github.com/Ziegfe1d/VWARD/tools/vward-core/internal/domainlifecycle"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/adaptive"
	coreexec "github.com/Ziegfe1d/VWARD/tools/vward-core/internal/exec"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/own"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/rci"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/router"
)

type serviceOperation struct {
	Kind     string                      `json:"kind"`
	Checks   *adaptive.MemberChecks      `json:"checks,omitempty"`
	Group    string                      `json:"group,omitempty"`
	Service  string                      `json:"service"`
	Tunnel   string                      `json:"tunnel"`
	Observed adaptive.Result             `json:"observed"`
	Image    *adaptive.ServiceRouteImage `json:"image,omitempty"`
}

func dispatchServiceOperation(entry string, op serviceOperation) error {
	_, err := dispatchServiceOperationOutput(entry, op)
	return err
}

type serviceOperationDeferred struct {
	cause  error
	reason string
}

func (e *serviceOperationDeferred) Error() string {
	return fmt.Sprintf("group operation deferred: %v reason=%s", e.cause, e.reason)
}
func (e *serviceOperationDeferred) Unwrap() error { return e.cause }

// The launcher reports its admission gate, not a confirmed configuration write.
// Old launchers and ambiguous output retain the exit code with an unknown reason.
func serviceOperationGate(output []byte) string {
	reason := "unknown"
	found := false
	for _, line := range bytes.Split(output, []byte{'\n'}) {
		value, ok := strings.CutPrefix(string(line), "VWARD_SERVICE_GATE=")
		if !ok {
			continue
		}
		if found {
			return "unknown"
		}
		found = true
		switch value {
		case "admission_missing", "component_disabled", "core_unverified", "admission_unavailable",
			"route_lock_unavailable", "update_in_progress", "recovery_unverified":
			reason = value
		}
	}
	return reason
}

func dispatchServiceOperationOutput(entry string, op serviceOperation) (string, error) {
	b, err := json.Marshal(op)
	if err != nil {
		return "", err
	}
	cmd := exec.Command("/bin/sh", entry, "core-service-apply")
	cmd.Stdin = bytes.NewReader(b)
	output, err := cmd.CombinedOutput()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 75 {
			return "", &serviceOperationDeferred{cause: err, reason: serviceOperationGate(output)}
		}
		detail := strings.TrimSpace(string(output))
		return "", fmt.Errorf("group operation: %w %s", err, detail)
	}
	return strings.TrimSpace(string(output)), nil
}

// Never reuse a receipt for the old optionless fixture syntax.
const globalDefaultExclusiveProof = "global-default-auto-reject-v1"

func serviceExclusiveVerified(version func() ([]byte, error), path, tunnel string) bool {
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0o600 || st.Size() != int64(67+len(globalDefaultExclusiveProof)+len(tunnel)) {
		return false
	}
	want, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	got, err := version()
	return err == nil && bytes.Equal(want, []byte(fmt.Sprintf("%s %x %s\n", globalDefaultExclusiveProof, sha256.Sum256(got), strings.ToLower(tunnel))))
}

// Run only as the child of the S91 admission shell holding the shared lock.
func serviceRouteApply(catalog, etc, lock string) error {
	owner, err := os.ReadFile(filepath.Join(lock, "pid"))
	if err != nil || strings.TrimSpace(string(owner)) != strconv.Itoa(os.Getppid()) {
		return fmt.Errorf("service route: routing admission is missing")
	}
	var request serviceOperation
	if err := decodeServicePlan(os.Stdin, &request); err != nil {
		return err
	}
	client := rci.New("", false)
	r := router.New(client, false)
	j := &journal.Journal{Dir: defaultJournal}
	var opID [12]byte
	if _, err := rand.Read(opID[:]); err != nil {
		return err
	}
	id := hex.EncodeToString(opID[:])
	if request.Kind == "stage-list-destination" {
		paths := own.Default()
		if etc != filepath.Join(paths.Etc, "route-engine") || !adaptive.IsDNSAutoTunnel(strings.ToLower(request.Tunnel)) {
			return fmt.Errorf("invalid native destination scope")
		}
		f := &adaptiveFlags{serviceCatalog: catalog, serviceBindings: filepath.Join(etc, "service-bindings.json"), tunDev: request.Tunnel}
		enabled := func() bool {
			p, e := os.ReadFile(filepath.Join(lock, "pid"))
			return e == nil && strings.TrimSpace(string(p)) == strconv.Itoa(os.Getppid()) && checkServiceMode(etc, false) == nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		client.Timeout = 2 * time.Second
		// No caller-supplied host, destination, policy or proof is used.
		res := runNativeDestination(ctx, nativeDetachedBackend{router.New(client, true)}, j, func(raw string, m, pre *ndm.Model) (lc.State, error) {
			return nativeLifecycleImage(raw, m, f, paths, pre)
		}, enabled,
			func(before, after *ndm.Model, g string) error {
				owed, _ := own.Claim(paths, before, g)
				if err := own.ContinueClaim(paths, before, after, g); err != nil {
					return err
				}
				got, _ := own.Claim(paths, after, g)
				if got != owed {
					return fmt.Errorf("ownership changed")
				}
				return nil
			})
		fmt.Println(res.State + " " + res.Reason)
		return nil
	}
	if request.Kind == "member-retire" {
		if request.Checks == nil {
			return fmt.Errorf("member retirement evidence is missing")
		}
		index, err := readServiceCatalog(catalog)
		if err != nil {
			return err
		}
		paths := own.Default()
		group := request.Checks.Entry.Group
		return index.RetireMember(r, j, "retire-"+id, *request.Checks, time.Now(), func() error {
			return checkMemberRetirement(paths, etc, group)
		}, func(before, after *ndm.Model, group string) error {
			return own.ContinueClaim(paths, before, after, group)
		})
	}
	if request.Kind == "member-cleanup" {
		return adaptive.PruneServiceGroup(r, j, "member-cleanup-"+id, request.Group, func() error {
			return checkServiceCleanup(own.Default(), etc, request.Group)
		})
	}
	if request.Kind == "member" {
		index, err := readServiceCatalog(catalog)
		if err != nil {
			return err
		}
		inputs, err := loadServiceInputs(catalog, filepath.Join(etc, "service-bindings.json"))
		if err != nil {
			return err
		}
		if inputs != nil {
			for _, dep := range inputs.byID[request.Service].Dependencies {
				host := request.Observed.Host
				if dep.Excluded && (host == dep.Host || strings.HasSuffix(host, "."+dep.Host) ||
					strings.HasSuffix(dep.Host, "."+host)) {
					return fmt.Errorf("domain %s overlaps functional exclusion %s", host, dep.Host)
				}
			}
		}
		target, err := applyServiceMember(r, j, fmt.Sprintf("member-%016x-%s", time.Now().UnixNano(), id), index, own.Default(), etc, request)
		if err != nil {
			return err
		}
		status := "added"
		switch {
		case target.Create:
			status = "created without route"
		case target.Covered:
			status = "covered"
		}
		fmt.Printf("group=%s host=%s result=%s\n", target.Group, request.Observed.Host, status)
		return nil
	}
	inputs, err := loadServiceInputs(catalog, filepath.Join(etc, "service-bindings.json"))
	if err != nil {
		return err
	}
	if inputs == nil {
		return fmt.Errorf("service route: functional bindings are missing")
	}
	// Extending an already selected native route needs no fabricated
	// firmware-wide Exclusive receipt: the writer can only add exact members
	// to that existing group and independently verify running + flash.
	if request.Kind == "selected" || request.Kind == "complete" {
		paths := own.Default()
		selections, err := readServiceSelections(paths)
		sel, found := selections[request.Service]
		if err != nil || !found || (request.Group != "" && request.Group != sel.group) {
			return fmt.Errorf("service route: selected group changed")
		}
		tunnel := sel.pin
		if tunnel == "auto" {
			tunnel = request.Tunnel
		}
		if !strings.EqualFold(tunnel, request.Tunnel) {
			return fmt.Errorf("service route: selected tunnel changed")
		}
		options := ndm.GlobalDNSRouteExclusiveOptions
		if request.Kind == "complete" {
			options = "auto"
		}
		request.Group = sel.group
		member := newNativeServiceMemberRouter(r, sel.group, request.Tunnel, options)
		if err := applyServiceOperation(member, j, "service-"+id, inputs, paths, etc, request, true); err != nil {
			return err
		}
		saved, link := "not_checked", "down_or_unavailable"
		if member.savedVerified {
			saved = "verified"
		}
		if member.linkReady() {
			link = "up"
		}
		fmt.Printf("state=native_membership_checked existing_route=unchanged saved=%s local_link=%s client_path=unverified\n", saved, link)
		return nil
	}
	exclusive := request.Kind == "return" || request.Kind == "withdraw" ||
		serviceExclusiveVerified(func() ([]byte, error) { return client.Get("show/version") }, filepath.Join(etc, "service-exclusive.sha256"), request.Tunnel)
	return applyServiceOperation(r, j, "service-"+id, inputs, own.Default(), etc, request, exclusive)
}

// A saved auto selection authorizes membership only, never a route change.
// A stale claim, opt-out or competing selection must stop the entire batch.
func completeSelectedList(r coreexec.Router, j *journal.Journal, op string, inputs *serviceInputs, paths own.Paths, etc string, request serviceOperation) error {
	input, found := inputs.byID[request.Service]
	if !found {
		return fmt.Errorf("unknown functional bindings for %s", request.Service)
	}
	if err := own.CheckAutomaticMembership(paths, request.Group); err != nil {
		return err
	}
	return inputs.catalog.CompleteAutoList(r, j, fmt.Sprintf("member-%016x-%s", time.Now().UnixNano(), op), request.Tunnel, input,
		func(m *ndm.Model, t adaptive.MemberTarget) error {
			if err := checkServiceMode(etc, false); err != nil {
				return err
			}
			if t.Group != request.Group || t.Create {
				return fmt.Errorf("selected group %s conflicts with %s", request.Group, t.Group)
			}
			if err := own.CheckAutomaticMembership(paths, t.Group); err != nil {
				return err
			}
			current, err := readServiceSelections(paths)
			if err != nil {
				return err
			}
			if current[request.Service] != (serviceSelection{group: t.Group, pin: "auto"}) {
				return fmt.Errorf("service %s: auto selection for %s changed", request.Service, t.Group)
			}
			for id, entry := range current {
				if id != request.Service && entry.group == t.Group {
					return fmt.Errorf("group %s is selected for %s", t.Group, id)
				}
			}
			if _, err := os.Lstat(filepath.Join(paths.Etc, "services/owned", t.Group)); !os.IsNotExist(err) {
				if valid, why := own.Claim(paths, m, t.Group); !valid {
					return fmt.Errorf("group %s ownership: %s", t.Group, why)
				}
			}
			return nil
		}, func(before, after *ndm.Model, group string) error {
			return own.ContinueClaim(paths, before, after, group)
		})
}

func applyServiceOperation(r coreexec.Router, j *journal.Journal, op string, inputs *serviceInputs, paths own.Paths, etc string, request serviceOperation, exclusive bool) error {
	checkMode := func() error { return checkServiceMode(etc, request.Kind == "withdraw") }
	if err := checkMode(); err != nil {
		return err
	}
	if request.Kind == "complete" {
		return completeSelectedList(r, j, op, inputs, paths, etc, request)
	}
	if !exclusive {
		return fmt.Errorf("service route: exclusive routing is unverified for this firmware and tunnel %s (service %s)", request.Tunnel, request.Service)
	}
	if _, found := inputs.byID[request.Service]; !found {
		return fmt.Errorf("service route: unknown functional bindings")
	}
	selections, err := readServiceSelections(paths)
	if err != nil {
		return err
	}
	selection, selected := selections[request.Service]
	if request.Kind == "selected" {
		if !selected || (request.Group != "" && selection.group != request.Group) {
			return fmt.Errorf("service route: panel selection changed")
		}
		return applySelectedService(r, j, op, inputs, paths, request, selection, checkMode)
	}
	if selected {
		return fmt.Errorf("service route: panel owns this decision")
	}
	var decision adaptive.ServicePolicyDecision
	switch request.Kind {
	case "discover":
		id, proposed, err := inputs.observe(request.Observed, false, false)
		if err != nil || id != request.Service || !proposed.RequireVPN {
			return fmt.Errorf("service route: insufficient service evidence")
		}
		decision = proposed
	case "return":
		model, err := r.Read([]string{"groups", "routes"})
		if err != nil {
			return err
		}
		if err := inputs.verifyRecoveryScope(model, request.Service); err != nil {
			return err
		}
		decision.Policy = adaptive.ServiceDirect
	case "withdraw":
		decision.Policy = adaptive.ServicePerDomain
	default:
		return fmt.Errorf("service route: unknown operation")
	}
	stillAutomatic := func() error {
		current, err := readServiceSelections(paths)
		if _, selected := current[request.Service]; err != nil || selected {
			return fmt.Errorf("service route: panel selection changed")
		}
		return checkMode()
	}
	if request.Kind == "discover" {
		err := commitExistingServiceScope(r, j, op, inputs, paths, request, decision, "", stillAutomatic)
		if !errors.Is(err, adaptive.ErrServiceGroupAbsent) {
			return err
		}
	}
	_, err = adaptive.CommitServiceRouteIf(r, j, op, request.Service, request.Tunnel, decision, exclusive, request.Image, stillAutomatic)
	return err
}

func applySelectedService(r coreexec.Router, j *journal.Journal, op string, inputs *serviceInputs, paths own.Paths,
	request serviceOperation, selection serviceSelection, checkMode func() error) error {
	target := selection.pin
	if target == "auto" {
		target = request.Tunnel
	}
	if !strings.EqualFold(target, request.Tunnel) {
		return fmt.Errorf("service route: selected tunnel lacks matching firmware evidence")
	}
	policy := adaptive.ServiceTrustedVPN
	if selection.pin != "auto" {
		policy = adaptive.ServiceManualVPN
	}
	input := inputs.byID[request.Service]
	input.Policy = policy
	decision, err := inputs.catalog.Decide(input)
	if err != nil {
		return err
	}
	return commitExistingServiceScope(r, j, op, inputs, paths, request, decision, selection.group, func() error {
		current, err := readServiceSelections(paths)
		if err != nil || current[request.Service] != selection {
			return fmt.Errorf("service route: panel selection changed")
		}
		return checkMode()
	})
}

func commitExistingServiceScope(r coreexec.Router, j *journal.Journal, op string, inputs *serviceInputs, paths own.Paths,
	request serviceOperation, decision adaptive.ServicePolicyDecision, selected string, checkPolicy func() error) error {
	return inputs.catalog.CommitServiceScope(r, j, fmt.Sprintf("member-%016x-%s", time.Now().UnixNano(), op),
		request.Service, request.Tunnel, decision, func(m *ndm.Model, t adaptive.MemberTarget) error {
			if err := checkPolicy(); err != nil {
				return err
			}
			if selected != "" && t.Group != selected {
				return fmt.Errorf("service route: selected group %s conflicts with %s", selected, t.Group)
			}
			selections, err := readServiceSelections(paths)
			if err != nil {
				return err
			}
			if entry, found := selections[request.Service]; selected != "" &&
				(!found || !selectedServiceCanExtend(paths, m, request.Service, entry, request.Tunnel)) {
				return fmt.Errorf("service route: selected group %s ownership changed", selected)
			}
			for id, entry := range selections {
				if id != request.Service && entry.group == t.Group {
					return fmt.Errorf("group %s is selected for %s", t.Group, id)
				}
			}
			return own.CheckAutomaticMembership(paths, t.Group)
		}, func(before, after *ndm.Model, group string) error {
			return own.ContinueClaim(paths, before, after, group)
		})
}

func checkServiceMode(etc string, withdraw bool) error {
	for _, flag := range []string{"adaptive.disabled", "core.observe", "adaptive-per-domain.on", "engine.shell"} {
		_, err := os.Lstat(filepath.Join(etc, flag))
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if (err == nil) != (flag == "adaptive-per-domain.on" && withdraw) {
			return fmt.Errorf("service route: mode flag %s does not allow this operation", flag)
		}
	}
	return nil
}

func applyServiceMember(r coreexec.Router, j *journal.Journal, op string, index *adaptive.ServiceCatalog,
	paths own.Paths, etc string, request serviceOperation) (adaptive.MemberTarget, error) {
	allowed := func(t adaptive.MemberTarget) error {
		if err := checkServiceMode(etc, false); err != nil {
			return err
		}
		selections, err := readServiceSelections(paths)
		if err != nil {
			return err
		}
		for id, selected := range selections {
			switch {
			case id == request.Service:
				if selected.group != t.Group || (selected.pin != "auto" &&
					!strings.EqualFold(selected.pin, request.Tunnel)) {
					return fmt.Errorf("panel selection conflicts with group %s", t.Group)
				}
			case selected.group == t.Group:
				return fmt.Errorf("group %s is selected for %s", t.Group, id)
			}
		}
		return own.CheckAutomaticMembership(paths, t.Group)
	}
	return index.CommitServiceMember(r, j, op, request.Service, request.Observed.Host, request.Tunnel,
		request.Observed.Outcome == adaptive.Add && request.Observed.Ad == "", allowed,
		func(before, after *ndm.Model, group string) error {
			return own.ContinueClaim(paths, before, after, group)
		})
}

func checkServiceCleanup(paths own.Paths, etc, group string) error {
	if err := checkServiceMode(etc, false); err != nil {
		return err
	}
	selections, err := readServiceSelections(paths)
	if err != nil {
		return err
	}
	for id, selected := range selections {
		if selected.group == group {
			return fmt.Errorf("group %s is selected for %s", group, id)
		}
	}
	return own.CheckAutomaticGroupCleanup(paths, group)
}

func checkMemberRetirement(paths own.Paths, etc, group string) error {
	if err := checkServiceMode(etc, false); err != nil {
		return err
	}
	selections, err := readServiceSelections(paths)
	if err != nil {
		return err
	}
	for service, selected := range selections {
		if selected.group == group && selected.pin != "auto" {
			return fmt.Errorf("explicit policy for %s retains group %s", service, group)
		}
	}
	return own.CheckAutomaticMembership(paths, group)
}
