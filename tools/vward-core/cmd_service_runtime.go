package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/adaptive"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/own"
)

// serviceInputs holds the verified bindings available for this router. A
// catalog row alone does not establish a required function or a VPN policy.
type serviceInputs struct {
	catalog *adaptive.ServiceCatalog
	byID    map[string]adaptive.ServicePolicyInput
}

func loadServiceInputs(catalogPath, bindingsPath string) (*serviceInputs, error) {
	file, err := os.Open(bindingsPath)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var bindings struct {
		Services []struct {
			ID           string                       `json:"id"`
			Dependencies []adaptive.ServiceDependency `json:"dependencies"`
		} `json:"services"`
	}
	if err := decodeServicePlan(file, &bindings); err != nil {
		return nil, err
	}
	index, err := readServiceCatalog(catalogPath)
	if err != nil {
		return nil, err
	}
	count := 0
	out := &serviceInputs{catalog: index, byID: make(map[string]adaptive.ServicePolicyInput)}
	for _, service := range bindings.Services {
		count += len(service.Dependencies)
		if service.ID == "" || out.byID[service.ID].Service != "" || count > 4096 {
			return nil, fmt.Errorf("invalid, duplicate or excessive service binding %q", service.ID)
		}
		input := adaptive.ServicePolicyInput{Service: service.ID, Dependencies: service.Dependencies}
		if _, err := index.Decide(input); err != nil {
			return nil, err
		}
		out.byID[service.ID] = input
	}
	return out, nil
}

func (s *serviceInputs) observe(res adaptive.Result, perDomain, automaticDisabled bool) (string, adaptive.ServicePolicyDecision, error) {
	if s == nil || perDomain || automaticDisabled || res.Outcome != adaptive.Add {
		return "", adaptive.ServicePolicyDecision{}, nil
	}
	id := s.catalog.ServiceForHost(res.Host)
	input, ok := s.byID[id]
	if !ok {
		return "", adaptive.ServicePolicyDecision{}, nil
	}
	decision, err := s.catalog.DecideObserved(input, res)
	return id, decision, err
}

// trusted checks the existing panel selections against the running native
// routes and their ownership proofs. A catalog match or enabled.tsv alone
// cannot supply the trusted policy.
func (s *serviceInputs) trusted(paths own.Paths, model *ndm.Model, tunnel string) (map[string]adaptive.ServicePolicyDecision, error) {
	file, err := os.Open(filepath.Join(paths.Etc, "services/enabled.tsv"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	const limit = 64 << 10
	content, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || len(content) > limit {
		return nil, fmt.Errorf("enabled services snapshot unreadable or oversized")
	}
	scanner := bufio.NewScanner(strings.NewReader(string(content)))
	seen := make(map[string]bool)
	results := make(map[string]adaptive.ServicePolicyDecision)
	for scanner.Scan() {
		id, rest, ok := strings.Cut(scanner.Text(), "\t")
		group, pin, field := strings.Cut(rest, "\t")
		if !ok || !field || id == "" || group == "" || pin == "" || strings.Contains(pin, "\t") || seen[id] {
			return nil, fmt.Errorf("incomplete or duplicate enabled service")
		}
		seen[id] = true
		input, found := s.byID[id]
		if !found {
			continue
		}
		target := pin
		if pin == "auto" {
			target = tunnel
		}
		routes := model.RoutesOf(group)
		if len(routes) != 1 || !strings.EqualFold(routes[0].Target, target) ||
			!adaptive.IsDNSAutoTunnel(strings.ToLower(target)) ||
			own.Service(paths, model, id, group, pin, target).Level != own.Full {
			continue
		}
		input.Policy = adaptive.ServiceTrustedVPN
		if pin != "auto" {
			input.Policy = adaptive.ServiceManualVPN
		}
		decision, err := s.catalog.Decide(input)
		if err != nil {
			return nil, err
		}
		results[id] = decision
	}
	return results, scanner.Err()
}
