package main

// Explicit OFF for the new bootstrap group, without the legacy fallback route
// insertion or broad inverse. The user's removal is committed in two proved
// native phases; uncertain outcomes retain the journal, never restore "auto".

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/adaptive"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/own"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/rci"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/router"
)

type bootstrapOffLocal struct {
	Seal, Claim string
	Enabled     bool
}

func bootstrapOffPrefix(id string) string { return bootstrapPrefix(id) + "off-" }
func offSignature(before, tunnel string) string {
	var keep []string
	for _, l := range strings.Split(strings.TrimSuffix(before, "\n"), "\n") {
		if l != "route="+tunnel+"\t"+ndm.GlobalDNSRouteExclusiveOptions {
			keep = append(keep, l)
		}
	}
	return strings.Join(keep, "\n") + "\n"
}
func offNativePhase(m *ndm.Model, group, tunnel, signature string, phase int) bool {
	if m == nil {
		return false
	}
	for _, a := range []string{"groups", "routes", "interfaces", "doh", "nameservers", "iproutes"} {
		if !m.Read[a] {
			return false
		}
	}
	if phase == 2 {
		return m.ServiceGroupNameUnused(group)
	}
	g := m.Groups[group]
	if g == nil || len(g.Other) != 0 {
		return false
	}
	sig, ok := m.Signature(group)
	if !ok {
		return false
	}
	if phase == 1 {
		return m.GroupHasNoReferences(group) && sig == offSignature(ndm.CanonicalSignature(signature), tunnel)
	}
	r := m.RoutesOf(group)
	return m.GroupHasOnlyRouteReference(group) && len(r) == 1 && r[0].Target == tunnel && r[0].Options == ndm.GlobalDNSRouteExclusiveOptions && sig == ndm.CanonicalSignature(signature)
}

func runServiceBootstrapOff(ctx context.Context, b detachedListBackend, j *journal.Journal, id, tunnel string,
	readLocal func() (bootstrapOffLocal, error), capability func() bool, finish func(string) error) error {
	hold := func(s string) error { return fmt.Errorf("exclusive bootstrap OFF HOLD: %s", s) }
	if !bootstrapID.MatchString(id) || !adaptive.IsDNSAutoTunnel(strings.ToLower(tunnel)) {
		return hold("invalid explicit scope")
	}
	group := adaptive.ServiceRouteGroup(id)
	prefix := bootstrapOffPrefix(id)
	raw, cur, e := b.Snapshot(ctx)
	if e != nil {
		return hold("native saved image unavailable")
	}
	loc, e := readLocal()
	if e != nil {
		return e
	}
	var op string
	for _, name := range j.Open() {
		if op != "" || !strings.HasPrefix(name, prefix) {
			return hold("another operation unresolved")
		}
		op = name
	}
	signature := loc.Claim
	outside := bootstrapOutside(raw, group, tunnel)
	cmds := []string{"dns-proxy no route object-group " + group + " " + tunnel, "no object-group fqdn " + group}
	if op == "" {
		if !loc.Enabled || signature == "" || !offNativePhase(cur, group, tunnel, signature, 0) || j.Gate() != nil || !capability() {
			return hold("exact owner or route unverifiable")
		}
		marker := cur.Groups[group].Description
		origin, ok := strings.CutPrefix(marker, "VWARD-")
		if !ok || !strings.HasPrefix(origin, bootstrapPrefix(id)) || strings.HasPrefix(origin, prefix) || !j.Saved(origin) {
			return hold("no saved bootstrap origin")
		}
		old, e := j.Pending(origin)
		if e != nil || len(old.Commands) < 3 || old.Commands[0] != "object-group fqdn "+group || old.Commands[1] != "object-group fqdn "+group+" description "+marker {
			return hold("bootstrap origin mismatch")
		}
		op = fmt.Sprintf("%s%016x", prefix, time.Now().UnixNano())
		pre := map[string]string{"group:" + group: cur.Fingerprint("group:" + group), "route:" + group: cur.Fingerprint("route:" + group), "bootstrap-claim": signature, "bootstrap-outside": outside, "bootstrap-intent": loc.Seal}
		if e = j.Begin(journal.Pending{Op: op, Commands: cmds, Pre: pre, Post: map[string]string{"group:" + group: "absent", "route:" + group: ""}, RequireSaveProof: true}); e != nil {
			return e
		}
	} else {
		p, e := j.Pending(op)
		if e != nil || !p.RequireSaveProof || !slices.Equal(p.Commands, cmds) || p.Pre["bootstrap-outside"] != outside || p.Pre["bootstrap-intent"] != loc.Seal {
			return hold("pending scope changed")
		}
		signature = p.Pre["bootstrap-claim"]
		if signature == "" {
			return hold("missing original ownership")
		}
	}
	stable := func(allowRemoved bool) bool {
		now, e := readLocal()
		return e == nil && now.Seal == loc.Seal && ((now.Enabled && now.Claim == signature) || (allowRemoved && (!now.Enabled || now.Claim == "") && (now.Claim == "" || now.Claim == signature)))
	}
	state := filepath.Join(j.Dir, op, "bootstrap.json")
	p, e := bootstrapState(state)
	if e != nil || p.Next > 2 {
		return hold("progress unreadable")
	}
	if p.Inflight {
		if !p.Acked || p.Next >= 2 || !offNativePhase(cur, group, tunnel, signature, p.Next+1) {
			return hold("previous OFF phase unresolved")
		}
		p.Next++
		p.Inflight = false
		p.Acked = false
		if e = bootstrapSaveState(state, p); e != nil {
			return e
		}
	}
	for p.Next < 2 {
		before, m, e := b.Snapshot(ctx)
		if e != nil || bootstrapOutside(before, group, tunnel) != outside || !offNativePhase(m, group, tunnel, signature, p.Next) || !stable(false) || !capability() {
			return hold("OFF preimage changed")
		}
		p.Inflight = true
		if e = bootstrapSaveState(state, p); e != nil {
			return e
		}
		ack, e := b.Send([]string{cmds[p.Next]})
		if e != nil || !nativeLifecycleAck(ack, []string{cmds[p.Next]}) {
			return hold("OFF ACK unverified")
		}
		p.Acked = true
		if e = bootstrapSaveState(state, p); e != nil {
			return e
		}
		r, m, e := b.Running(ctx)
		if e != nil || bootstrapOutside(r, group, tunnel) != outside || !offNativePhase(m, group, tunnel, signature, p.Next+1) || !stable(false) {
			return hold("OFF pre-save readback changed")
		}
		ack, e = b.Send([]string{"system configuration save"})
		if e != nil || !nativeLifecycleAck(ack, []string{"system configuration save"}) {
			return hold("OFF save ACK unverified")
		}
		raw, cur, e = b.Snapshot(ctx)
		if e != nil || bootstrapOutside(raw, group, tunnel) != outside || !offNativePhase(cur, group, tunnel, signature, p.Next+1) || !stable(false) {
			return hold("OFF independent save unverified")
		}
		p.Next++
		p.Inflight = false
		p.Acked = false
		if e = bootstrapSaveState(state, p); e != nil {
			return e
		}
	}
	if !stable(true) || !offNativePhase(cur, group, tunnel, signature, 2) {
		return hold("OFF final scope changed")
	}
	if e = finish(signature); e != nil {
		return e
	}
	if !stable(true) {
		return hold("OFF local publication changed")
	}
	if e = j.Finish(op, journal.Outcome{State: "done", Reason: "exclusive group removal independently saved; no fallback route inserted", Saved: true, Applied: 2}); e != nil {
		return e
	}
	fmt.Println("state=native_service_disabled saved=verified client_path=unverified group=" + group)
	return nil
}

func serviceBootstrapOffCLI(etc, lock, jdir, id, tunnel string) error {
	owner, e := os.ReadFile(filepath.Join(lock, "pid"))
	if e != nil || strings.TrimSpace(string(owner)) != strconv.Itoa(os.Getppid()) || !bootstrapID.MatchString(id) {
		return fmt.Errorf("OFF admission missing")
	}
	paths := own.Default()
	if etc != filepath.Join(paths.Etc, "route-engine") {
		return fmt.Errorf("invalid route state path")
	}
	j := &journal.Journal{Dir: jdir}
	group := adaptive.ServiceRouteGroup(id)
	// A crash during local completion may leave no service row. Only the exact
	// previously persisted OFF operation can recover its original tunnel.
	if tunnel == "" {
		for _, o := range j.Open() {
			if strings.HasPrefix(o, bootstrapOffPrefix(id)) {
				p, e := j.Pending(o)
				if e != nil {
					return e
				}
				f := strings.Fields(p.Pre["route:"+group])
				if len(f) != 3 || f[1] != "auto" || f[2] != "reject" {
					return fmt.Errorf("OFF original route unverified")
				}
				tunnel = f[0]
			}
		}
	}
	row := id + "\t" + group + "\t" + tunnel
	enabled := filepath.Join(paths.Etc, "services/enabled.tsv")
	claim := filepath.Join(paths.Etc, "services/owned", group)
	readRows := func() (string, string, bool, error) {
		raw, e := detachedFile(enabled, false, false)
		if e != nil {
			return "", "", false, e
		}
		if raw != "" && !strings.HasSuffix(raw, "\n") {
			return "", "", false, fmt.Errorf("malformed enabled frame")
		}
		var other strings.Builder
		present := false
		seen := map[string]bool{}
		for _, l := range strings.Split(strings.TrimSuffix(raw, "\n"), "\n") {
			if raw == "" {
				break
			}
			f := strings.Split(l, "\t")
			if len(f) != 3 || seen[f[0]] {
				return "", "", false, fmt.Errorf("invalid enabled rows")
			}
			seen[f[0]] = true
			if f[0] == id {
				if l != row {
					return "", "", false, fmt.Errorf("different service selection")
				}
				present = true
				continue
			}
			if f[1] == group {
				return "", "", false, fmt.Errorf("group selected elsewhere")
			}
			other.WriteString(l + "\n")
		}
		return raw, other.String(), present, nil
	}
	read := func() (bootstrapOffLocal, error) {
		_, other, present, e := readRows()
		if e != nil {
			return bootstrapOffLocal{}, e
		}
		c, e := detachedFile(claim, false, true)
		if e != nil {
			return bootstrapOffLocal{}, e
		}
		if c == "" {
			if _, e = os.Lstat(claim); !os.IsNotExist(e) {
				return bootstrapOffLocal{}, fmt.Errorf("empty ownership claim")
			}
		}
		return bootstrapOffLocal{Seal: bootstrapHash(other + "\x00" + row), Claim: c, Enabled: present}, nil
	}
	finish := func(sig string) error {
		raw, other, present, e := readRows()
		if e != nil {
			return e
		}
		if present {
			if e = bootstrapWriteLocal(enabled, []byte(other), 0644, raw, false); e != nil {
				return e
			}
		}
		current, e := detachedFile(claim, false, true)
		if e != nil {
			return e
		}
		if current != "" {
			if current != sig {
				return fmt.Errorf("claim changed before OFF publication")
			}
			if e = os.Remove(claim); e != nil {
				return e
			}
			d, e := os.Open(filepath.Dir(claim))
			if e != nil {
				return e
			}
			defer d.Close()
			return d.Sync()
		}
		return nil
	}
	r := router.New(rci.New("127.0.0.1:79", false), true)
	r.C.Timeout = 2 * time.Second
	version, e := r.C.Get("show/version")
	if e != nil || !bootstrapFirmware(version) {
		return fmt.Errorf("OFF firmware capability unverified")
	}
	capability := func() bool {
		v, e := r.C.Get("show/version")
		return e == nil && bootstrapHash(string(v)) == bootstrapHash(string(version))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	return runServiceBootstrapOff(ctx, nativeDetachedBackend{r}, j, id, tunnel, read, capability, finish)
}
