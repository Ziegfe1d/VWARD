package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/adaptive"
	coreexec "github.com/Ziegfe1d/VWARD/tools/vward-core/internal/exec"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/own"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/rci"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/router"
)

type serviceOperation struct {
	Kind     string                      `json:"kind"`
	Service  string                      `json:"service"`
	Tunnel   string                      `json:"tunnel"`
	Observed adaptive.Result             `json:"observed"`
	Image    *adaptive.ServiceRouteImage `json:"image,omitempty"`
}

func dispatchServiceOperation(entry string, op serviceOperation) error {
	b, err := json.Marshal(op)
	if err != nil {
		return err
	}
	cmd := exec.Command("/bin/sh", entry, "core-service-apply")
	cmd.Stdin = bytes.NewReader(b)
	output, err := cmd.CombinedOutput()
	if err != nil {
		detail := strings.TrimSpace(string(output))
		return fmt.Errorf("group operation: %w %s", err, detail)
	}
	return nil
}

func serviceExclusiveVerified(version func() ([]byte, error), path, tunnel string) bool {
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0o600 || st.Size() != int64(66+len(tunnel)) {
		return false
	}
	want, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	got, err := version()
	return err == nil && bytes.Equal(want, []byte(fmt.Sprintf("%x %s\n", sha256.Sum256(got), strings.ToLower(tunnel))))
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
	inputs, err := loadServiceInputs(catalog, filepath.Join(etc, "service-bindings.json"))
	if err != nil {
		return err
	}
	if inputs == nil {
		return fmt.Errorf("service route: functional bindings are missing")
	}
	client := rci.New("", false)
	exclusive := request.Kind == "return" || request.Kind == "withdraw" ||
		serviceExclusiveVerified(func() ([]byte, error) { return client.Get("show/version") }, filepath.Join(etc, "service-exclusive.sha256"), request.Tunnel)
	j := &journal.Journal{Dir: defaultJournal}
	var opID [12]byte
	if _, err := rand.Read(opID[:]); err != nil {
		return err
	}
	return applyServiceOperation(router.New(client, false), j, "service-"+hex.EncodeToString(opID[:]), inputs, own.Default(), etc, request, exclusive)
}

func applyServiceOperation(r coreexec.Router, j *journal.Journal, op string, inputs *serviceInputs, paths own.Paths, etc string, request serviceOperation, exclusive bool) error {
	checkMode := func() error {
		for _, flag := range []string{"adaptive.disabled", "core.observe", "adaptive-per-domain.on"} {
			_, err := os.Lstat(filepath.Join(etc, flag))
			if err != nil && !os.IsNotExist(err) {
				return err
			}
			if (err == nil) != (flag == "adaptive-per-domain.on" && request.Kind == "withdraw") {
				return fmt.Errorf("service route: routing mode changed or adaptive writes are disabled")
			}
		}
		return nil
	}
	if err := checkMode(); err != nil {
		return err
	}
	if !exclusive {
		return fmt.Errorf("service route: exclusive routing is unverified for this firmware")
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
		if !selected {
			return fmt.Errorf("service route: panel selection changed")
		}
		return verifySelectedService(r, inputs, paths, request, selection)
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
		decision.Policy = adaptive.ServiceDirect
	case "withdraw":
		decision.Policy = adaptive.ServicePerDomain
	default:
		return fmt.Errorf("service route: unknown operation")
	}
	_, err = adaptive.CommitServiceRouteIf(r, j, op, request.Service, request.Tunnel, decision, exclusive, request.Image, func() error {
		current, err := readServiceSelections(paths)
		if _, selected := current[request.Service]; err != nil || selected {
			return fmt.Errorf("service route: panel selection changed")
		}
		return checkMode()
	})
	return err
}

func verifySelectedService(r coreexec.Router, inputs *serviceInputs, paths own.Paths, request serviceOperation, selection serviceSelection) error {
	model, err := r.Read([]string{"groups", "routes", "interfaces", "doh", "nameservers"})
	if err != nil {
		return err
	}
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
	if own.Service(paths, model, request.Service, selection.group, selection.pin, target).Level != own.Full {
		return fmt.Errorf("service route: selected group ownership changed")
	}
	return adaptive.VerifySelectedServiceRoute(model, selection.group, target, decision)
}
