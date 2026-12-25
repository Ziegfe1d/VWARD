package main

import (
	"context"
	"fmt"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/adaptive"
	lc "github.com/Ziegfe1d/VWARD/tools/vward-core/internal/domainlifecycle"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/rci"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/router"
)

// A production adapter for an already selected, already routed service. It
// grants membership writes only. Native route creation or retargeting still
// requires its own admission. The local interface state is not client proof.
type nativeServiceMemberRouter struct {
	backend                 detachedListBackend
	group, tunnel, options  string
	linkReady               func() bool
	lastRaw, baseRaw        string
	last, base              *ndm.Model
	requested, acknowledged map[string]bool
	savedVerified           bool
}

func newNativeServiceMemberRouter(r *router.RCI, group, tunnel, options string) *nativeServiceMemberRouter {
	client := rci.New(r.C.Addr, false)
	client.Timeout = 2 * time.Second
	return &nativeServiceMemberRouter{backend: nativeDetachedBackend{r: router.New(client, true)}, group: group, tunnel: tunnel, options: options, linkReady: func() bool {
		dev, err := net.InterfaceByName(strings.ToLower(tunnel))
		return err == nil && dev.Flags&net.FlagUp != 0
	}}
}
func (r *nativeServiceMemberRouter) RequiresDurableReadback() bool { return true }
func (r *nativeServiceMemberRouter) valid(m *ndm.Model) bool {
	if m == nil || !m.Read["interfaces"] || !m.GroupHasOnlyRouteReference(r.group) || !adaptive.IsDNSAutoTunnel(strings.ToLower(r.tunnel)) || !slices.ContainsFunc(m.Interfaces, func(i string) bool { return strings.EqualFold(i, r.tunnel) }) {
		return false
	}
	g := m.Groups[r.group]
	rs := m.RoutesOf(r.group)
	return g != nil && len(g.Other) == 0 && len(rs) == 1 && strings.EqualFold(rs[0].Target, r.tunnel) && rs[0].Options == r.options && (r.options == "auto" || r.options == ndm.GlobalDNSRouteExclusiveOptions)
}
func (r *nativeServiceMemberRouter) Read([]string) (*ndm.Model, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	raw, m, err := r.backend.Running(ctx)
	if err != nil || !r.valid(m) {
		return nil, fmt.Errorf("service route: native selected configuration unverified")
	}
	// Initial admission requires the chosen local tunnel interface. After a
	// write, permit readback even if the link fails; do not mutate the route.
	if r.base == nil && (r.linkReady == nil || !r.linkReady()) {
		return nil, fmt.Errorf("service route: selected local device unavailable")
	}
	r.lastRaw, r.last = raw, m.Clone()
	return m, nil
}
func (r *nativeServiceMemberRouter) Send(commands []string) ([]rci.Result, error) {
	hold := func() ([]rci.Result, error) { return nil, fmt.Errorf("service route: native membership/readback held") }
	if r.last == nil || len(commands) == 0 || len(commands) > 300 {
		return hold()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	saving := len(commands) == 1 && commands[0] == "system configuration save"
	if r.base == nil {
		if saving || r.linkReady == nil || !r.linkReady() {
			return hold()
		}
		raw, m, err := r.backend.Snapshot(ctx)
		if err != nil || raw != r.lastRaw || !r.valid(m) {
			return hold()
		}
		r.baseRaw, r.base = raw, m.Clone()
		r.requested = map[string]bool{}
		r.acknowledged = map[string]bool{}
	}
	raw, current, err := r.backend.Running(ctx)
	if err != nil || raw != r.lastRaw || !r.valid(current) || detachedOutside(raw, r.group) != detachedOutside(r.baseRaw, r.group) {
		return hold()
	}
	// Match all group properties against the known baseline, except the exact
	// requested member inserts (and their inverse during compensation).
	normalized := current.Clone()
	for h := range r.requested {
		if slices.Contains(normalized.Groups[r.group].Include, h) {
			if normalized.Apply("no object-group fqdn "+r.group+" include "+h) != nil {
				return hold()
			}
		}
	}
	if normalized.Fingerprint("group:"+r.group) != r.base.Fingerprint("group:"+r.group) || current.Fingerprint("route:"+r.group) != r.base.Fingerprint("route:"+r.group) {
		return hold()
	}
	if saving {
		// Never publish an unapplied/uncertain change and never treat ACK as an
		// independent flash read. Unknown save outcomes stay in the journal.
		// The authorized write already happened. A later tunnel outage does
		// not authorize retargeting or another insertion; finishing its exact
		// save/readback is safe even with the chosen local tunnel now down.
		result, e := r.backend.Send(commands)
		if e != nil || len(result) != 1 || (result[0].Status != "ok" && result[0].Status != "") {
			return hold()
		}
		verified, m, e := r.backend.Snapshot(ctx)
		if e != nil || verified != raw || !r.valid(m) {
			return hold()
		}
		r.savedVerified = true
		return result, nil
	}
	additions := map[string]bool{}
	for _, cmd := range commands {
		remove := strings.HasPrefix(cmd, "no ")
		parts := strings.Fields(strings.TrimPrefix(cmd, "no "))
		if len(parts) != 5 || parts[0] != "object-group" || parts[1] != "fqdn" || parts[2] != r.group || parts[3] != "include" || !lc.ValidHost(parts[4]) {
			return hold()
		}
		h := parts[4]
		if remove {
			if !r.acknowledged[h] || !slices.Contains(current.Groups[r.group].Include, h) {
				return hold()
			}
		} else {
			if len(r.requested) != 0 || r.linkReady == nil || !r.linkReady() || slices.Contains(r.base.Groups[r.group].Include, h) || additions[h] {
				return hold()
			}
			additions[h] = true
		}
	}
	for h := range additions {
		r.requested[h] = true
	}
	out, err := r.backend.Send(commands)
	// A partial/unknown reply may have changed native state. Do not remove
	// an attempted member during compensation unless its ACK identified
	// that exact insertion. The journal retains unresolved outcomes.
	if err == nil && len(out) == len(commands) {
		for i, cmd := range commands {
			parts := strings.Fields(cmd)
			if len(parts) == 5 && additions[parts[4]] && out[i].Status == "ok" && out[i].Command == cmd {
				r.acknowledged[parts[4]] = true
			}
		}
	}
	return out, err
}
