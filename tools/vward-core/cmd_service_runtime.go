package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/adaptive"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/own"
)

// serviceInputs holds the functional bindings from the bundled catalog or a
// local profile. Catalog membership alone establishes neither a function nor
// the route it should use.
type serviceInputs struct {
	catalog *adaptive.ServiceCatalog
	byID    map[string]adaptive.ServicePolicyInput
}

func loadServiceInputs(catalogPath, bindingsPath string) (*serviceInputs, error) {
	if bindingsPath == "" {
		return nil, nil
	}
	file, err := os.Open(bindingsPath)
	hasLocalProfile := err == nil
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if hasLocalProfile {
		defer file.Close()
	}
	type binding struct {
		ID           string                       `json:"id"`
		Dependencies []adaptive.ServiceDependency `json:"dependencies"`
	}
	var bindings struct {
		Services []binding `json:"services"`
	}
	if hasLocalProfile {
		if err := decodeServicePlan(file, &bindings); err != nil {
			return nil, err
		}
	}
	services, err := readServiceCatalogEntries(catalogPath)
	if err != nil {
		return nil, err
	}
	if !hasLocalProfile {
		for _, service := range services {
			if len(service.RoutingDependencies) != 0 {
				bindings.Services = append(bindings.Services, binding{service.ID, service.RoutingDependencies})
			}
		}
	}
	if len(bindings.Services) == 0 {
		return nil, nil
	}
	index, err := adaptive.NewServiceCatalog(services)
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
		// Validate the full explicitly selectable scope, while auto mode still
		// holds RU dependencies. This does not select or enable a service.
		input.Policy = adaptive.ServiceManualVPN
		decision, err := index.Decide(input)
		if err != nil {
			return nil, err
		}
		if !hasLocalProfile && decision.Incomplete {
			return nil, fmt.Errorf("incomplete bundled service binding %q", service.ID)
		}
		input.Policy = adaptive.ServiceUnknown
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

func (s *serviceInputs) routeObservation(res adaptive.Result, perDomain bool, tunnel string) (serviceOperation, error) {
	id, decision, err := s.observe(res, perDomain, false)
	if err != nil || !decision.RequireVPN || decision.Incomplete {
		return serviceOperation{}, err
	}
	return serviceOperation{Kind: "discover", Service: id, Tunnel: tunnel, Observed: res}, nil
}

type serviceSelection struct {
	group string
	pin   string
}

func readServiceSelections(paths own.Paths) (map[string]serviceSelection, error) {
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
	selections := make(map[string]serviceSelection)
	for scanner.Scan() {
		id, rest, ok := strings.Cut(scanner.Text(), "\t")
		group, pin, field := strings.Cut(rest, "\t")
		if !ok || !field || id == "" || group == "" || pin == "" || strings.Contains(pin, "\t") || selections[id].group != "" {
			return nil, fmt.Errorf("incomplete or duplicate enabled service")
		}
		selections[id] = serviceSelection{group: group, pin: pin}
	}
	return selections, scanner.Err()
}

// A panel reference is not proof of route ownership. Keep the two kinds
// of work separate: verify a trusted policy, or complete an existing auto
// list without touching its route. S91 re-reads both inputs before writing.
type selectionPlan struct {
	trusted    map[string]adaptive.ServicePolicyDecision
	operations map[string]serviceOperation
	refused    map[string]error
}

func (s *serviceInputs) selectionPlan(paths own.Paths, model *ndm.Model, tunnel string) (selectionPlan, error) {
	plan := selectionPlan{
		trusted:    make(map[string]adaptive.ServicePolicyDecision),
		operations: make(map[string]serviceOperation),
		refused:    make(map[string]error),
	}
	selections, err := readServiceSelections(paths)
	if err != nil {
		return selectionPlan{}, err
	}
	for id, selection := range selections {
		input, found := s.byID[id]
		if !found {
			continue
		}
		routes := model.RoutesOf(selection.group)
		req := serviceOperation{Kind: "selected", Service: id, Tunnel: tunnel, Group: selection.group}
		target := selection.pin
		if target == "auto" {
			target = tunnel
		}
		req.Tunnel = target
		if len(routes) != 1 {
			plan.refused[id] = fmt.Errorf("group %s has %d routes, expected one via %s", selection.group, len(routes), target)
			continue
		}
		route := routes[0]
		if !strings.EqualFold(route.Target, target) || !adaptive.IsDNSAutoTunnel(strings.ToLower(target)) {
			plan.refused[id] = fmt.Errorf("group %s routes via %s, expected VPN %s", selection.group, route.Target, target)
			continue
		}
		completeNeeded := true
		if selection.pin == "auto" && route.Options == "auto" {
			req.Kind = "complete"
			mandatory := input
			mandatory.Policy = adaptive.ServiceTrustedVPN
			mandatory.Dependencies = slices.DeleteFunc(slices.Clone(input.Dependencies), func(d adaptive.ServiceDependency) bool { return !d.Required && !d.Excluded })
			decision, e := s.catalog.Decide(mandatory)
			completeNeeded = e != nil || !selectedMembershipCovered(model.Groups[selection.group], decision)
			if completeNeeded {
				plan.operations[id] = req
			}
		}
		if !selectedServiceCanExtend(paths, model, id, selection, target) {
			if req.Kind != "complete" {
				plan.refused[id] = fmt.Errorf("group %s lacks proof for exclusive routing via %s", selection.group, target)
			}
			continue
		}
		input.Policy = adaptive.ServiceTrustedVPN
		if selection.pin != "auto" {
			input.Policy = adaptive.ServiceManualVPN
		}
		decision, err := s.catalog.Decide(input)
		if err != nil {
			return selectionPlan{}, err
		}
		plan.trusted[id] = decision
		if req.Kind == "complete" {
			if completeNeeded {
				plan.operations[id] = req
			}
		} else if !selectedMembershipCovered(model.Groups[selection.group], decision) {
			plan.operations[id] = req
		}
	}
	return plan, nil
}

// A narrow snapshot can establish that no membership insertion is needed.
// This only suppresses periodic writer dispatch; it cannot establish saved
// state, path readiness, or permit a change on the router.
func selectedMembershipCovered(g *ndm.Group, d adaptive.ServicePolicyDecision) bool {
	if g == nil || len(g.Other) != 0 || d.Incomplete || len(d.Domains) == 0 {
		return false
	}
	under := func(host string, parents []string) bool {
		for _, p := range parents {
			if host == p || strings.HasSuffix(host, "."+p) {
				return true
			}
		}
		return false
	}
	for _, h := range d.Domains {
		if !under(h, g.Include) || under(h, g.Exclude) {
			return false
		}
	}
	for _, h := range d.Exclude {
		if under(h, g.Include) && !under(h, g.Exclude) {
			return false
		}
	}
	return true
}

func selectedServiceCanExtend(paths own.Paths, model *ndm.Model, id string, selection serviceSelection, target string) bool {
	if own.Service(paths, model, id, selection.group, selection.pin, target).Level == own.Full {
		return true
	}
	// A persisted explicit reference can extend a compatible group. A lost
	// or stale existing claim must still prevent a write.
	if selection.pin != "auto" || own.CheckAutomaticMembership(paths, selection.group) != nil {
		return false
	}
	routes := model.RoutesOf(selection.group)
	if len(routes) != 1 || routes[0].Options != ndm.GlobalDNSRouteExclusiveOptions {
		return false
	}
	_, err := os.Lstat(filepath.Join(paths.Etc, "services/owned", selection.group))
	return os.IsNotExist(err)
}

type serviceRecoveryRound struct {
	image    adaptive.ServiceRouteImage
	decision adaptive.ServicePolicyDecision
}

type serviceRecoveryRounds struct {
	inputs    *serviceInputs
	ids       []string
	next      int
	lastCheck time.Time
	series    map[string]serviceRecoveryRound
	retryAt   map[string]time.Time
}

func newServiceRecoveryRounds(inputs *serviceInputs) *serviceRecoveryRounds {
	return &serviceRecoveryRounds{
		inputs:  inputs,
		ids:     slices.Sorted(maps.Keys(inputs.byID)),
		series:  make(map[string]serviceRecoveryRound),
		retryAt: make(map[string]time.Time),
	}
}

// Pause invalidates the observations, not the routes or pending backoff.
func (n *serviceRecoveryRounds) pause() { clear(n.series) }

func (n *serviceRecoveryRounds) owned(j *journal.Journal, model *ndm.Model) map[string]adaptive.OwnedServiceRoute {
	routes := make(map[string]adaptive.OwnedServiceRoute)
	for _, id := range n.ids {
		if model.Groups[adaptive.ServiceRouteGroup(id)] == nil {
			continue
		}
		record, err := adaptive.RecoverServiceRouteOwnership(j, model, id)
		if err == nil && record != nil && record.Policy == adaptive.ServiceAutomaticVPN {
			routes[id] = *record
		}
	}
	return routes
}

func (s *serviceInputs) verifyRecoveryScope(model *ndm.Model, id string) error {
	input := s.byID[id]
	input.Policy = adaptive.ServiceAutomaticVPN
	decision, err := s.catalog.Decide(input)
	if err != nil {
		return err
	}
	return adaptive.VerifyServiceRecoveryScope(model, id, decision)
}

func (n *serviceRecoveryRounds) recoverable(j *journal.Journal, model *ndm.Model) map[string]adaptive.OwnedServiceRoute {
	routes := n.owned(j, model)
	for id := range routes {
		if err := n.inputs.verifyRecoveryScope(model, id); err != nil {
			delete(routes, id)
		}
	}
	return routes
}

func (n *serviceRecoveryRounds) recheck(ctx context.Context, now time.Time, active bool, routes map[string]adaptive.OwnedServiceRoute, selections map[string]serviceSelection, probe func(context.Context, string, string) adaptive.ProbeResult) (string, adaptive.ServicePolicyDecision, error) {
	if !active || now.IsZero() || !n.lastCheck.IsZero() && now.Before(n.lastCheck) {
		n.pause()
		return "", adaptive.ServicePolicyDecision{}, nil
	}
	n.lastCheck = now
	// A series may cross midnight, but an old/changed route or admission
	// cannot lend successful observations to the current whole-service scope.
	for id, round := range n.series {
		route, exists := routes[id]
		_, selected := selections[id]
		if !exists || route.Image != round.image || selected ||
			now.Sub(round.decision.LastSuccess) > 30*time.Minute ||
			round.decision.LastSuccess.After(now) {
			delete(n.series, id)
		}
	}
	for range n.ids {
		current := n.next
		id := n.ids[current]
		n.next = (current + 1) % len(n.ids)
		route, found := routes[id]
		_, selected := selections[id]
		if !found || selected || route.Policy != adaptive.ServiceAutomaticVPN || now.Before(n.retryAt[id]) {
			continue
		}
		previous := n.series[id].decision
		input := n.inputs.byID[id]
		// A complete whole-service round, never count a truncated set of
		// endpoints as recovery. Cost is a conservative upper bound: even
		// if the catalog later excludes an endpoint it cannot exceed this.
		required := map[[2]string]bool{}
		for _, d := range input.Dependencies {
			if d.Required {
				required[[2]string{d.Host, d.ProbePath}] = true
			}
		}
		if len(required) > backgroundEndpointCap {
			delete(n.series, id)
			n.retryAt[id] = now.Add(time.Hour)
			return "", adaptive.ServicePolicyDecision{}, fmt.Errorf("service %s exceeds bounded background round", id)
		}
		input.Policy, input.CheckedAt = route.Policy, now
		input.DirectStreak, input.LastSuccess, input.RecoveryScope = previous.DirectStreak, previous.LastSuccess, previous.RecoveryScope
		result, err := n.inputs.catalog.RecheckService(ctx, input, probe)
		if err == nil && ctx.Err() == nil {
			if result.DirectStreak > 0 {
				n.series[id] = serviceRecoveryRound{image: route.Image, decision: result}
				// Finish at most the three successful confirmations before
				// rotating; a failed/unknown service cannot monopolize turns.
				n.next = current
			} else {
				delete(n.series, id)
				if result.Policy != adaptive.ServiceDirect {
					n.retryAt[id] = now.Add(10 * time.Minute)
				}
			}
		} else {
			delete(n.series, id)
			n.retryAt[id] = now.Add(10 * time.Minute)
			if err == nil {
				err = ctx.Err()
			}
			return "", adaptive.ServicePolicyDecision{}, err
		}
		return id, result, nil
	}
	return "", adaptive.ServicePolicyDecision{}, nil
}
