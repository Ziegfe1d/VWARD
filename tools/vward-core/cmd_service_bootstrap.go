package main

// Explicit service VPN bootstrap. Only a fresh, reserved service group may be
// created by this path. No DNS upstream, existing group, or default route is
// written. The empty group and exclusive route must each be independently saved
// before the first include. An unresolved native result is never replayed.

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/adaptive"
	lc "github.com/Ziegfe1d/VWARD/tools/vward-core/internal/domainlifecycle"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/own"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/rci"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/router"
)

var bootstrapID = regexp.MustCompile(`^[a-z0-9][a-z0-9.@_-]{0,62}$`)

type bootstrapProgress struct {
	Next     int  `json:"next"`
	Inflight bool `json:"inflight"`
	Acked    bool `json:"acked"`
}
type bootstrapIntent struct {
	Decision    adaptive.ServicePolicyDecision
	Committed   bool
	ClaimExists bool
	Seal        string // catalog/profile/local selection and policy generation
}

func bootstrapHash(x string) string    { return fmt.Sprintf("%x", sha256.Sum256([]byte(x))) }
func bootstrapPrefix(id string) string { return "service-bootstrap-" + bootstrapHash(id)[:16] + "-" }

// Only the exact new group stanza and exact requested native route may differ.
// No other route/DNS/global configuration is hidden from the CAS.
func bootstrapOutside(raw, group, tunnel string) string {
	raw = detachedOutside(raw, group)
	var b strings.Builder
	inDNS := false
	for _, line := range strings.Split(raw, "\n") {
		if len(line) > 0 && line[0] != ' ' && line[0] != '\t' {
			inDNS = line == "dns-proxy"
		}
		if inDNS && strings.TrimSpace(line) == "route object-group "+group+" "+tunnel+" "+ndm.GlobalDNSRouteExclusiveOptions {
			continue
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return bootstrapHash(b.String())
}
func bootstrapWrite(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	f, e := os.CreateTemp(dir, ".bootstrap-*")
	if e != nil {
		return e
	}
	name := f.Name()
	defer os.Remove(name)
	if e = f.Chmod(mode); e == nil {
		_, e = f.Write(data)
	}
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e == nil {
		e = ce
	}
	if e != nil {
		return e
	}
	if e = os.Rename(name, path); e != nil {
		return e
	}
	d, e := os.Open(dir)
	if e != nil {
		return e
	}
	defer d.Close()
	return d.Sync()
}

// Compare the local owner's file immediately before atomic replacement. An
// absent claim/selection is published with hard-link creation, not overwrite.
func bootstrapWriteLocal(path string, data []byte, mode os.FileMode, before string, absent bool) error {
	dir := filepath.Dir(path)
	f, e := os.CreateTemp(dir, ".bootstrap-local-*")
	if e != nil {
		return e
	}
	name := f.Name()
	defer os.Remove(name)
	if e = f.Chmod(mode); e == nil {
		_, e = f.Write(data)
	}
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e == nil {
		e = ce
	}
	if e != nil {
		return e
	}
	if absent {
		if e = os.Link(name, path); e != nil {
			return e
		}
	} else {
		current, e := detachedFile(path, true, mode == 0600)
		if e != nil || current != before {
			return fmt.Errorf("local publication CAS mismatch")
		}
		if e = os.Rename(name, path); e != nil {
			return e
		}
	}
	d, e := os.Open(dir)
	if e != nil {
		return e
	}
	defer d.Close()
	return d.Sync()
}

func bootstrapState(path string) (bootstrapProgress, error) {
	var p bootstrapProgress
	raw, e := detachedFile(path, false, true)
	if e != nil {
		return p, e
	}
	if raw == "" {
		if _, e := os.Lstat(path); !os.IsNotExist(e) {
			return p, fmt.Errorf("empty bootstrap progress")
		}
		return p, nil
	}
	if e = json.Unmarshal([]byte(raw), &p); e != nil || p.Next < 0 || p.Next > 3 || p.Acked && !p.Inflight || p.Next == 3 && p.Inflight {
		return p, fmt.Errorf("invalid bootstrap progress")
	}
	return p, nil
}
func bootstrapSaveState(path string, p bootstrapProgress) error {
	data, e := json.Marshal(p)
	if e != nil {
		return e
	}
	return bootstrapWrite(path, data, 0600)
}

// Match each independently observed native image, not the command ACK.
// The newly created marker binds the group to this exact operation.
func bootstrapPhase(m *ndm.Model, group, tunnel, mark string, hosts []string, phase int) bool {
	if m == nil {
		return false
	}
	for _, a := range []string{"groups", "routes", "interfaces", "doh", "nameservers", "iproutes"} {
		if !m.Read[a] {
			return false
		}
	}
	if !slices.Contains(m.Interfaces, tunnel) {
		return false
	}
	if phase == 0 {
		return m.ServiceGroupNameUnused(group)
	}
	g := m.Groups[group]
	if g == nil || g.Description != mark || len(g.Exclude) != 0 || len(g.Other) != 0 {
		return false
	}
	want := []string(nil)
	if phase == 3 {
		want = slices.Clone(hosts)
	}
	got := slices.Clone(g.Include)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) || len(g.Lines) != len(want)+1 {
		return false
	}
	if phase == 1 {
		return m.GroupHasNoReferences(group)
	}
	rs := m.RoutesOf(group)
	return m.GroupHasOnlyRouteReference(group) && len(rs) == 1 && rs[0].Target == tunnel && rs[0].Options == ndm.GlobalDNSRouteExclusiveOptions
}

func bootstrapCommands(group, tunnel, mark string, hosts []string) [][]string {
	add := make([]string, 0, len(hosts))
	for _, h := range hosts {
		add = append(add, "object-group fqdn "+group+" include "+h)
	}
	return [][]string{
		{"object-group fqdn " + group, "object-group fqdn " + group + " description " + mark},
		{"dns-proxy route object-group " + group + " " + tunnel + " " + ndm.GlobalDNSRouteExclusiveOptions},
		add,
	}
}

func runServiceBootstrap(ctx context.Context, b detachedListBackend, j *journal.Journal, id, tunnel string,
	readIntent func() (bootstrapIntent, error), ready func() bool, finish func(*ndm.Model, string) error) error {
	hold := func(reason string) error { return fmt.Errorf("exclusive bootstrap HOLD: %s", reason) }
	if !bootstrapID.MatchString(id) || !adaptive.IsDNSAutoTunnel(strings.ToLower(tunnel)) {
		return hold("invalid explicit service or tunnel")
	}
	group := adaptive.ServiceRouteGroup(id)
	it, e := readIntent()
	if e != nil {
		return e
	}
	d := it.Decision
	if d.Policy != adaptive.ServiceManualVPN || !d.RequireVPN || d.Incomplete || len(d.Domains) == 0 || len(d.Domains) > 300 || len(d.Exclude) != 0 {
		return hold("unverified or excluded service scope")
	}
	// Existing planner is the authority for catalog, shared/RU policy and foreign
	// overlaps. The explicit VPN decision includes only its validated dependencies.
	stable := func(allowPublished bool) bool {
		now, e := readIntent()
		return e == nil && (allowPublished || !now.Committed && !now.ClaimExists) && now.Seal == it.Seal && now.Decision.Policy == d.Policy && slices.Equal(now.Decision.Domains, d.Domains) && slices.Equal(now.Decision.Exclude, d.Exclude) && !now.Decision.Incomplete
	}
	raw, cur, e := b.Snapshot(ctx)
	if e != nil {
		return hold("running/flash unavailable")
	}
	prefix := bootstrapPrefix(id)
	var op string
	for _, name := range j.Open() {
		if !strings.HasPrefix(name, prefix) || op != "" {
			return hold("another operation unresolved")
		}
		op = name
	}
	fresh := op == ""
	if fresh {
		if it.Committed {
			return hold("existing service selection")
		}
		if j.Gate() != nil || !bootstrapPhase(cur, group, tunnel, "", nil, 0) || !ready() {
			return hold("empty group name or active tunnel unverified")
		}
		op = fmt.Sprintf("%s%016x", prefix, time.Now().UnixNano())
	}
	mark := "VWARD-" + op
	phases := bootstrapCommands(group, tunnel, mark, d.Domains)
	var cmds []string
	for _, p := range phases {
		cmds = append(cmds, p...)
	}
	outside := bootstrapOutside(raw, group, tunnel)
	// Force all existing policy checks on every phase. This is a read-only
	// plan: the actual writer below sends only the phase's exact commands.
	var owned *adaptive.ServiceRouteImage
	if !fresh && cur.Groups[group] != nil {
		image := adaptive.ServiceRouteImageFor(cur, group)
		owned = &image
	}
	if _, e := adaptive.BuildServiceRoute(cur, id, tunnel, d, owned); e != nil {
		return hold(e.Error())
	}
	area, route := "group:"+group, "route:"+group
	if fresh {
		post := cur.Clone()
		for _, c := range cmds {
			if post.Apply(c) != nil {
				return hold("invalid phase model")
			}
		}
		pre := map[string]string{area: cur.Fingerprint(area), route: cur.Fingerprint(route), "bootstrap-outside": outside, "bootstrap-intent": it.Seal}
		if !stable(false) || j.Begin(journal.Pending{Op: op, Commands: cmds, Pre: pre, Post: map[string]string{area: post.Fingerprint(area), route: post.Fingerprint(route)}, RequireSaveProof: true}) != nil {
			return hold("intent or journal changed")
		}
	} else {
		p, e := j.Pending(op)
		if e != nil || !p.RequireSaveProof || !slices.Equal(p.Commands, cmds) || p.Pre["bootstrap-outside"] != outside || p.Pre["bootstrap-intent"] != it.Seal {
			return hold("pending scope or intent changed")
		}
	}
	statePath := filepath.Join(j.Dir, op, "bootstrap.json")
	p, e := bootstrapState(statePath)
	if e != nil {
		return hold("progress unreadable")
	}
	if (it.Committed || it.ClaimExists) && p.Next < 3 {
		return hold("selection appeared before saved membership")
	}
	if p.Inflight {
		// Never replay an ambiguous/missing/wrong native ACK. An independently
		// saved exact postimage may finish a previously acknowledged phase.
		if !p.Acked || !bootstrapPhase(cur, group, tunnel, mark, d.Domains, p.Next+1) {
			return hold("previous native phase unresolved")
		}
		p.Next++
		p.Inflight = false
		p.Acked = false
		if e = bootstrapSaveState(statePath, p); e != nil {
			return e
		}
	}
	for p.Next < 3 {
		if now, e := readIntent(); e != nil || now.Committed || now.ClaimExists {
			return hold("selection prematurely published")
		}
		if !stable(false) || !ready() || !bootstrapPhase(cur, group, tunnel, mark, d.Domains, p.Next) {
			return hold("selected scope or tunnel changed")
		}
		// Repeat A/B/A immediately before the phase; after this point any
		// racing external edit is detected before save and is never undone.
		freshRaw, freshModel, se := b.Snapshot(ctx)
		if se != nil || bootstrapOutside(freshRaw, group, tunnel) != outside || !bootstrapPhase(freshModel, group, tunnel, mark, d.Domains, p.Next) || !stable(false) {
			return hold("native phase preimage changed")
		}
		p.Inflight = true
		if e = bootstrapSaveState(statePath, p); e != nil {
			return e
		}
		ack, e := b.Send(phases[p.Next])
		if e != nil || !nativeLifecycleAck(ack, phases[p.Next]) {
			return hold("native phase ACK unverified")
		}
		p.Acked = true
		if e = bootstrapSaveState(statePath, p); e != nil {
			return e
		}
		r, m, e := b.Running(ctx)
		if e != nil || bootstrapOutside(r, group, tunnel) != outside || !bootstrapPhase(m, group, tunnel, mark, d.Domains, p.Next+1) || !stable(false) {
			return hold("native phase pre-save readback changed")
		}
		ack, e = b.Send([]string{"system configuration save"})
		if e != nil || !nativeLifecycleAck(ack, []string{"system configuration save"}) {
			return hold("save ACK unverified")
		}
		raw, cur, e = b.Snapshot(ctx)
		if e != nil || bootstrapOutside(raw, group, tunnel) != outside || !bootstrapPhase(cur, group, tunnel, mark, d.Domains, p.Next+1) || !stable(false) {
			return hold("independent native save unverified")
		}
		p.Next++
		p.Inflight = false
		p.Acked = false
		if e = bootstrapSaveState(statePath, p); e != nil {
			return e
		}
	}
	if !stable(true) || !ready() || !bootstrapPhase(cur, group, tunnel, mark, d.Domains, 3) {
		return hold("final selected image changed")
	}
	if e = finish(cur, group); e != nil {
		return e
	}
	if !stable(true) {
		return hold("local selection publication changed")
	}
	if e = j.Finish(op, journal.Outcome{State: "done", Reason: "exclusive configuration saved independently; client path unverified", Saved: true, Applied: len(cmds)}); e != nil {
		return e
	}
	fmt.Println("state=native_exclusive_configuration_verified saved=verified client_path=unverified group=" + group)
	return nil
}

// Capture only local authority for the explicitly requested service. Never
// synthesize an enabled row before its exact native transaction is complete.
func serviceBootstrapCLI(catalog, etc, lock, jdir, id, tunnel string) error {
	owner, e := os.ReadFile(filepath.Join(lock, "pid"))
	if e != nil || strings.TrimSpace(string(owner)) != strconv.Itoa(os.Getppid()) {
		return fmt.Errorf("bootstrap routing admission missing")
	}
	if !bootstrapID.MatchString(id) {
		return fmt.Errorf("invalid service")
	}
	paths := own.Default()
	if etc != filepath.Join(paths.Etc, "route-engine") {
		return fmt.Errorf("invalid route state path")
	}
	group := adaptive.ServiceRouteGroup(id)
	enabled := filepath.Join(paths.Etc, "services/enabled.tsv")
	claim := filepath.Join(paths.Etc, "services/owned", group)
	read := func() (bootstrapIntent, error) {
		if e := checkServiceMode(etc, false); e != nil {
			return bootstrapIntent{}, e
		}
		if e := own.CheckAutomaticMembership(paths, group); e != nil {
			return bootstrapIntent{}, e
		}
		// Explicit DoH assignment is not consent to an ordinary VPN route.
		intents, e := detachedFile(filepath.Join(paths.Etc, "doh-service-intents.private"), false, true)
		if e != nil {
			return bootstrapIntent{}, e
		}
		if intents == "" {
			if _, e := os.Lstat(filepath.Join(paths.Etc, "doh-service-intents.private")); !os.IsNotExist(e) {
				return bootstrapIntent{}, fmt.Errorf("empty or malformed DoH intent")
			}
		}
		dohCatalog, e := detachedFile(filepath.Join(paths.Etc, "doh-catalog.private"), false, true)
		if e != nil {
			return bootstrapIntent{}, e
		}

		selections, e := detachedFile(enabled, false, false)
		if e != nil {
			return bootstrapIntent{}, e
		}
		var other []string
		committed := false
		for _, l := range strings.Split(strings.TrimSuffix(selections, "\n"), "\n") {
			if l == "" {
				continue
			}
			f := strings.Split(l, "\t")
			if len(f) != 3 {
				return bootstrapIntent{}, fmt.Errorf("invalid selections")
			}
			if f[0] == id {
				if committed {
					return bootstrapIntent{}, fmt.Errorf("duplicate selection")
				}
				committed = true
				if f[1] != group || f[2] != tunnel {
					return bootstrapIntent{}, fmt.Errorf("existing selection differs")
				}
				continue
			}
			if f[1] == group {
				return bootstrapIntent{}, fmt.Errorf("group selected elsewhere")
			}
			other = append(other, l)
		}
		// Existing signed-shipped functional catalog is the scope authority.
		// Local bindings are permitted only by the existing validator; bind both.
		files := []string{catalog, filepath.Join(etc, "service-bindings.json"), "/opt/var/lib/vward/services/catalog.json"}
		activeDoHCatalog := catalog
		var hashes []string
		for i, path := range files {
			st, e := os.Lstat(path)
			if os.IsNotExist(e) && i > 0 {
				hashes = append(hashes, "absent")
				continue
			}
			if e != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0022 != 0 || st.Size() > 2<<20 {
				return bootstrapIntent{}, fmt.Errorf("service catalog unverified")
			}
			stat, ok := st.Sys().(*syscall.Stat_t)
			if !ok || int(stat.Uid) != os.Getuid() {
				return bootstrapIntent{}, fmt.Errorf("service catalog owner unverified")
			}
			b, e := os.ReadFile(path)
			after, ae := os.Lstat(path)
			if e != nil || ae != nil || !os.SameFile(st, after) || after.Size() != st.Size() || after.ModTime() != st.ModTime() || int64(len(b)) != st.Size() {
				return bootstrapIntent{}, fmt.Errorf("service catalog changed while reading")
			}
			hashes = append(hashes, bootstrapHash(string(b)))
			if i == 2 {
				activeDoHCatalog = path
			}
		}
		inputs, e := loadServiceInputs(catalog, files[1])
		if e != nil || inputs == nil {
			return bootstrapIntent{}, fmt.Errorf("functional scope unavailable")
		}
		input, ok := inputs.byID[id]
		if !ok {
			return bootstrapIntent{}, fmt.Errorf("unknown functional service")
		}
		input.Policy = adaptive.ServiceManualVPN
		decision, e := inputs.catalog.Decide(input)
		if e != nil {
			return bootstrapIntent{}, e
		}
		dohServices, e := readServiceCatalogEntries(activeDoHCatalog)
		if e != nil {
			return bootstrapIntent{}, fmt.Errorf("DoH service inventory unverified")
		}
		if _, e = adaptive.NewServiceCatalog(dohServices); e != nil {
			return bootstrapIntent{}, fmt.Errorf("DoH service inventory invalid")
		}
		if e = bootstrapDoHGuard(intents, dohCatalog, dohServices, id, decision.Domains); e != nil {
			return bootstrapIntent{}, e
		}
		seal := bootstrapHash(strings.Join(append(hashes, strings.Join(other, "\n"), intents, dohCatalog, id, tunnel), "\x00"))
		_, claimErr := os.Lstat(claim)
		if claimErr != nil && !os.IsNotExist(claimErr) {
			return bootstrapIntent{}, claimErr
		}
		return bootstrapIntent{Decision: decision, Seal: seal, Committed: committed, ClaimExists: claimErr == nil}, nil
	}
	// No preexisting claim/selection can be borrowed. Resume only an exact
	// pending operation; already published row is accepted only during its commit.
	j := &journal.Journal{Dir: jdir}
	pending := false
	for _, o := range j.Open() {
		if strings.HasPrefix(o, bootstrapPrefix(id)) {
			pending = true
		}
	}
	if !pending {
		if _, e := os.Lstat(claim); !os.IsNotExist(e) {
			return fmt.Errorf("existing group ownership not bootstrap")
		}
		sels, e := readServiceSelections(paths)
		if e != nil || sels[id].group != "" {
			return fmt.Errorf("service already selected")
		}
	}
	finish := func(m *ndm.Model, g string) error {
		sig, ok := m.Signature(g)
		if !ok {
			return fmt.Errorf("native signature unavailable")
		}
		if _, e := detachedDir(filepath.Dir(enabled), false); e != nil {
			return e
		}
		if _, e := detachedDir(filepath.Dir(claim), false); e != nil {
			return e
		}
		if e := os.MkdirAll(filepath.Dir(claim), 0700); e != nil {
			return e
		}
		current, e := detachedFile(claim, false, true)
		if e != nil {
			return e
		}
		if current != "" && current != sig {
			return fmt.Errorf("claim changed")
		}
		if current == "" {
			if _, e = os.Lstat(claim); !os.IsNotExist(e) {
				return fmt.Errorf("empty or foreign claim")
			}
			if e = bootstrapWriteLocal(claim, []byte(sig), 0600, "", true); e != nil {
				return e
			}
		}
		raw, e := detachedFile(enabled, false, false)
		if e != nil {
			return e
		}
		row := id + "\t" + g + "\t" + tunnel + "\n"
		for _, l := range strings.Split(raw, "\n") {
			if l == strings.TrimSuffix(row, "\n") {
				return nil
			}
			if strings.HasPrefix(l, id+"\t") {
				return fmt.Errorf("service selection changed")
			}
		}
		if raw != "" && !strings.HasSuffix(raw, "\n") {
			return fmt.Errorf("enabled frame malformed")
		}
		_, stErr := os.Lstat(enabled)
		if stErr != nil && !os.IsNotExist(stErr) {
			return stErr
		}
		return bootstrapWriteLocal(enabled, []byte(raw+row), 0644, raw, os.IsNotExist(stErr))
	}
	r := router.New(rci.New("127.0.0.1:79", false), true)
	r.C.Timeout = 2 * time.Second
	version, e := r.C.Get("show/version")
	if e != nil || !bootstrapFirmware(version) {
		return fmt.Errorf("exclusive syntax capability unverified")
	}
	ready := func() bool {
		dev, e := net.InterfaceByName(strings.ToLower(tunnel))
		if e != nil || dev.Flags&net.FlagUp == 0 || dev.Flags&net.FlagRunning == 0 {
			return false
		}
		got, e := r.C.Get("show/version")
		return e == nil && bootstrapHash(string(got)) == bootstrapHash(string(version))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	return runServiceBootstrap(ctx, nativeDetachedBackend{r}, j, id, tunnel, read, ready, finish)
}

func bootstrapFirmware(raw []byte) bool {
	var v struct {
		Release string `json:"release"`
		Title   string `json:"title"`
	}
	if strings.Count(string(raw), `"release"`) != 1 || strings.Count(string(raw), `"title"`) != 1 || json.Unmarshal(raw, &v) != nil {
		return false
	}
	return (strings.HasPrefix(v.Release, "5.01.") && regexp.MustCompile(`^5\.1\.[0-9]+$`).MatchString(v.Title)) || (strings.HasPrefix(v.Release, "5.02.") && regexp.MustCompile(`^5\.2\.[0-9]+$`).MatchString(v.Title))
}

// The DoH intent and endpoint files are private durable TSV, not authority to
// rewrite a service. Reject malformed frames, duplicate IDs, dangling server
// references, and any suffix overlap with the actual DoH inventory.
func bootstrapDoHGuard(intent, endpoints string, services []adaptive.CatalogService, id string, desired []string) error {
	bad := func() error { return fmt.Errorf("DoH intent, endpoint or selected domain conflict") }
	rev := regexp.MustCompile(`^[1-9][0-9]{0,7}$`)
	serverID := regexp.MustCompile(`^s[1-9][0-9]{0,7}$`)
	if intent == "" {
		return nil
	}
	if len(intent) > 49152 || !strings.HasSuffix(intent, "\n") || strings.ContainsAny(intent, "\x00\r") {
		return bad()
	}
	rows := strings.Split(strings.TrimSuffix(intent, "\n"), "\n")
	if len(rows) > 513 {
		return bad()
	}
	header := strings.Split(rows[0], "\t")
	if len(header) != 2 || header[0] != "VWARD_DOH_INTENT_V1" || !rev.MatchString(header[1]) {
		return bad()
	}
	selected := map[string]string{}
	for _, l := range rows[1:] {
		f := strings.Split(l, "\t")
		if len(f) != 3 || !bootstrapID.MatchString(f[0]) || selected[f[0]] != "" || !serverID.MatchString(f[1]) || !slices.Contains([]string{"auto", "vpn", "isp", "wait"}, f[2]) || f[0] == id {
			return bad()
		}
		selected[f[0]] = f[1]
	}
	if len(selected) == 0 {
		return nil
	}
	if endpoints == "" || len(endpoints) > 32768 || !strings.HasSuffix(endpoints, "\n") || strings.ContainsAny(endpoints, "\x00\r") {
		return bad()
	}
	erows := strings.Split(strings.TrimSuffix(endpoints, "\n"), "\n")
	if len(erows) > 33 {
		return bad()
	}
	h := strings.Split(erows[0], "\t")
	if len(h) != 2 || h[0] != "VWARD_DOH_CATALOG_V1" || !rev.MatchString(h[1]) {
		return bad()
	}
	n, _ := strconv.Atoi(h[1])
	urls := map[string]bool{}
	seen := map[string]bool{}
	url := regexp.MustCompile(`^https://[A-Za-z0-9.-]+(:[0-9]+)?(/[A-Za-z0-9._~/-]*)?$`)
	for _, l := range erows[1:] {
		f := strings.Split(l, "\t")
		if len(f) != 2 || !serverID.MatchString(f[0]) || seen[f[0]] || urls[f[1]] || !url.MatchString(f[1]) {
			return bad()
		}
		k, _ := strconv.Atoi(f[0][1:])
		if k > n {
			return bad()
		}
		seen[f[0]] = true
		urls[f[1]] = true
	}
	byID := map[string][]string{}
	for _, s := range services {
		if _, ok := byID[s.ID]; ok {
			return bad()
		}
		byID[s.ID] = s.Domains
	}
	for service, ep := range selected {
		domains, ok := byID[service]
		if !ok || len(domains) == 0 || !seen[ep] {
			return bad()
		}
		for _, a := range domains {
			a = strings.ToLower(strings.TrimSuffix(a, "."))
			if !lc.ValidHost(a) {
				return bad()
			}
			for _, b := range desired {
				if a == b || strings.HasSuffix(a, "."+b) || strings.HasSuffix(b, "."+a) {
					return bad()
				}
			}
		}
	}
	return nil
}
