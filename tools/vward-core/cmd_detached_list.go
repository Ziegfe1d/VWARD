package main

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/domaininventory"
	lc "github.com/Ziegfe1d/VWARD/tools/vward-core/internal/domainlifecycle"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/listops"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/own"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/rci"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/router"
)

var detachedName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)

// Explicit owner commands only. A complete configuration must show no native
// references, including routes, and no unknown group syntax. Never borrow a
// pre-existing name even on case-insensitive collisions or dangling references.
func detachedListPlan(m *ndm.Model, op listops.Op) ([]string, error) {
	refuse := func(reason string) ([]string, error) { return nil, fmt.Errorf("%s", reason) }
	low := strings.ToLower(op.Group)
	if m == nil || !detachedName.MatchString(op.Group) || low == "adaptiveauto" || low == strings.ToLower(ndm.RUWANGroupName) || strings.HasPrefix(low, "vwardservice-") {
		return refuse("reserved_or_invalid_group")
	}
	for _, a := range []string{"groups", "routes", "doh", "nameservers", "iproutes", "interfaces"} {
		if !m.Read[a] {
			return refuse("incomplete_configuration")
		}
	}
	for g := range m.Groups {
		if strings.EqualFold(g, op.Group) && g != op.Group {
			return refuse("case_collision")
		}
	}
	base := "object-group fqdn " + op.Group
	if op.Kind == "create" {
		if !m.ServiceGroupNameUnused(op.Group) {
			return refuse("name_not_free")
		}
		if op.Domain == "" {
			return []string{base}, nil
		}
		if !lc.ValidHost(op.Domain) {
			return refuse("invalid_domain")
		}
		return []string{base, base + " include " + op.Domain}, nil
	}
	g := m.Groups[op.Group]
	if g == nil || len(g.Other) != 0 || !m.GroupHasNoReferences(op.Group) {
		return refuse("group_is_bound_or_unverified")
	}
	switch op.Kind {
	case "delete":
		if op.Domain != "" {
			return refuse("invalid_request")
		}
		return []string{"no " + base}, nil
	case "clear":
		if op.Domain != "" {
			return refuse("invalid_request")
		}
		var c []string
		for _, h := range g.Include {
			if !lc.ValidHost(h) {
				return refuse("unknown_member")
			}
			c = append(c, "no "+base+" include "+h)
		}
		return c, nil
	case "add", "remove", "exclude", "unexclude":
		if !lc.ValidHost(op.Domain) {
			return refuse("invalid_domain")
		}
		kind := "include"
		if op.Kind == "exclude" || op.Kind == "unexclude" {
			kind = "exclude"
		}
		same, other := g.Include, g.Exclude
		if kind == "exclude" {
			same, other = g.Exclude, g.Include
		}
		have := slices.Contains(same, op.Domain)
		remove := op.Kind == "remove" || op.Kind == "unexclude"
		if remove {
			if !have {
				return nil, nil
			}
			return []string{"no " + base + " " + kind + " " + op.Domain}, nil
		}
		if have {
			return nil, nil
		}
		if len(g.Include)+len(g.Exclude) >= 300 || slices.Contains(other, op.Domain) {
			return refuse("conflict_or_capacity")
		}
		return []string{base + " " + kind + " " + op.Domain}, nil
	}
	return refuse("unsupported_operation")
}

type detachedListBackend interface {
	Snapshot(context.Context) (string, *ndm.Model, error)
	Running(context.Context) (string, *ndm.Model, error)
	Send([]string) ([]rci.Result, error)
}
type nativeDetachedBackend struct{ r *router.RCI }

func (b nativeDetachedBackend) Running(ctx context.Context) (string, *ndm.Model, error) {
	x, e := domaininventory.NativeRunningConfiguration(ctx)
	if e != nil {
		return "", nil, e
	}
	m := ndm.ParseRunning(x)
	n, e := b.r.Read([]string{"groups", "routes", "doh"})
	if e != nil || !sameLifecycleScope(m, n) {
		return "", nil, fmt.Errorf("native_scope_changed")
	}
	return x, m, nil
}
func (b nativeDetachedBackend) Snapshot(ctx context.Context) (string, *ndm.Model, error) {
	x, e := domaininventory.NativeConfigurationPair(ctx, func() (string, error) { return domaininventory.NativeRunningConfiguration(ctx) })
	if e != nil {
		return "", nil, e
	}
	m := ndm.ParseRunning(x)
	n, e := b.r.Read([]string{"groups", "routes", "doh"})
	if e != nil || !sameLifecycleScope(m, n) {
		return "", nil, fmt.Errorf("native_scope_changed")
	}
	return x, m, nil
}
func (b nativeDetachedBackend) Send(c []string) ([]rci.Result, error) { return b.r.Send(c) }

// Read local authority only from regular, owner-controlled files beneath the
// expected directories. Absence of optional files is distinct from ambiguous
// or unreadable data. No shell evaluation of profile values.
func detachedFile(path string, required, private bool) (string, error) {
	st, e := os.Lstat(path)
	if os.IsNotExist(e) && !required {
		return "", nil
	}
	if e != nil || !st.Mode().IsRegular() || st.Size() > 65536 || st.Mode().Perm()&0022 != 0 {
		return "", fmt.Errorf("local_file_unverified")
	}
	uid, ok := st.Sys().(*syscall.Stat_t)
	if !ok || int(uid.Uid) != os.Getuid() || (private && st.Mode().Perm() != 0600 && st.Mode().Perm() != 0400) {
		return "", fmt.Errorf("local_file_unverified")
	}
	b, e := os.ReadFile(path)
	if e != nil || len(b) > 65536 || strings.ContainsAny(string(b), "\x00\r") {
		return "", fmt.Errorf("local_file_unverified")
	}
	return string(b), nil
}
func detachedDir(path string, required bool) ([]os.DirEntry, error) {
	st, e := os.Lstat(path)
	if os.IsNotExist(e) && !required {
		return nil, nil
	}
	if e != nil || !st.IsDir() || st.Mode().Perm()&0022 != 0 {
		return nil, fmt.Errorf("local_directory_unverified")
	}
	uid, ok := st.Sys().(*syscall.Stat_t)
	if !ok || int(uid.Uid) != os.Getuid() {
		return nil, fmt.Errorf("local_directory_unverified")
	}
	es, e := os.ReadDir(path)
	if e != nil || len(es) > 4096 {
		return nil, fmt.Errorf("local_directory_unverified")
	}
	return es, nil
}
func detachedAssignments(raw string) (map[string]string, error) {
	out := map[string]string{}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		low := strings.ToLower(key)
		if !ok || key == "" || key != strings.TrimSpace(key) {
			return nil, fmt.Errorf("local_assignment_invalid")
		}
		if _, dup := out[low]; dup {
			return nil, fmt.Errorf("duplicate_local_assignment")
		}
		val = strings.TrimSpace(val)
		if len(val) >= 2 && ((val[0] == '\'' && val[len(val)-1] == '\'') || (val[0] == '"' && val[len(val)-1] == '"')) {
			val = val[1 : len(val)-1]
		}
		if strings.ContainsAny(val, "\t\n\r\x00\"'`$;|&<>") {
			return nil, fmt.Errorf("local_assignment_invalid")
		}
		out[low] = val
	}
	return out, nil
}
func detachedLocalAllowed(paths own.Paths, group string) error {
	if _, e := detachedDir(paths.Etc, true); e != nil {
		return e
	}
	for _, path := range []string{"route-engine", "services"} {
		if _, e := detachedDir(filepath.Join(paths.Etc, path), false); e != nil {
			return e
		}
	}
	raw, e := detachedFile(filepath.Join(paths.Etc, "device.conf"), true, true)
	if e != nil {
		return e
	}
	p, e := detachedAssignments(raw)
	if e != nil {
		return e
	}
	g := p["vward_policy_group"]
	if !detachedName.MatchString(g) || strings.EqualFold(g, group) {
		return fmt.Errorf("policy_group_unknown_or_reserved")
	}
	ip, ie := netip.ParseAddr(p["vward_lan_address"])
	sub, se := netip.ParsePrefix(p["vward_lan_subnet"])
	if ie != nil || se != nil || !ip.Is4() || !sub.Addr().Is4() || !sub.Contains(ip) {
		return fmt.Errorf("profile_lan_invalid")
	}
	for _, key := range []string{"vward_lan_interface", "vward_wan_interface", "vward_tunnel_interface"} {
		if !detachedName.MatchString(p[key]) {
			return fmt.Errorf("profile_interface_invalid")
		}
	}
	if base := p["vward_rci_base"]; base != "" && base != "http://127.0.0.1:79/rci" {
		return fmt.Errorf("profile_rci_not_native")
	}
	raw, e = detachedFile(filepath.Join(paths.Etc, "route-engine/domain-lists.conf"), false, false)
	if e != nil {
		return e
	}
	prefs, e := detachedAssignments(raw)
	if e != nil {
		return e
	}
	for k, v := range prefs {
		if k == "service_adopt" {
			if v != "0" && v != "1" {
				return fmt.Errorf("preferences_unverified")
			}
			continue
		}
		prefix, name, ok := strings.Cut(k, ".")
		if !ok || (prefix != "managed" && prefix != "watch") || !detachedName.MatchString(name) || (v != "0" && v != "1") {
			return fmt.Errorf("preferences_unverified")
		}
		if strings.EqualFold(name, group) {
			return fmt.Errorf("local_group_preference")
		}
	}
	raw, e = detachedFile(filepath.Join(paths.Etc, "services/enabled.tsv"), false, false)
	if e != nil {
		return e
	}
	ids, groups := map[string]bool{}, map[string]bool{}
	for _, line := range strings.Split(raw, "\n") {
		if line == "" {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) != 3 || f[0] == "" || !detachedName.MatchString(f[1]) || !detachedName.MatchString(f[2]) {
			return fmt.Errorf("service_binding_invalid")
		}
		id, g := strings.ToLower(f[0]), strings.ToLower(f[1])
		if ids[id] || groups[g] {
			return fmt.Errorf("duplicate_service_binding")
		}
		ids[id] = true
		groups[g] = true
		if strings.EqualFold(g, group) {
			return fmt.Errorf("service_binding_exists")
		}
	}
	for _, path := range []string{"services/owned", "route-engine/domain-lists", "route-engine/domain-lists.dns"} {
		es, e := detachedDir(filepath.Join(paths.Etc, path), false)
		if e != nil {
			return e
		}
		seen := map[string]bool{}
		for _, entry := range es {
			n := strings.ToLower(entry.Name())
			if seen[n] || !entry.Type().IsRegular() || !detachedName.MatchString(n) {
				return fmt.Errorf("local_state_unverified")
			}
			seen[n] = true
			if strings.EqualFold(n, group) {
				return fmt.Errorf("local_group_reference")
			}
		}
	}
	if _, e := detachedDir(paths.Backup, false); e != nil {
		return e
	}
	pending, e := detachedDir(filepath.Join(paths.Backup, "service-transactions"), false)
	if e != nil {
		return e
	}
	for _, entry := range pending {
		if !entry.IsDir() {
			return fmt.Errorf("service_transaction_unverified")
		}
		if _, e := os.Lstat(filepath.Join(paths.Backup, "service-transactions", entry.Name(), "pending")); !os.IsNotExist(e) {
			return fmt.Errorf("service_transaction_pending")
		}
	}
	return own.CheckAutomaticGroupCleanup(paths, group)
}

// Strip only the exact, known detached stanza (and its own separator), never
// references elsewhere. This makes a global save refuse unrelated mutations.
func detachedOutside(raw, group string) string {
	var b strings.Builder
	skip := false
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		if line == "object-group fqdn "+group {
			skip = true
			continue
		}
		if skip {
			if strings.HasPrefix(line, "!") {
				skip = false
				continue
			}
			if len(line) == 0 || line[0] == ' ' || line[0] == '\t' {
				continue
			}
			skip = false
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}

func runDetachedList(ctx context.Context, b detachedListBackend, j *journal.Journal, op listops.Op, allowed func(string) error) *listops.Result {
	return runDetachedListCAS(ctx, b, j, op, allowed, "")
}
func runDetachedListCAS(ctx context.Context, b detachedListBackend, j *journal.Journal, op listops.Op, allowed func(string) error, expectedPre string) *listops.Result {
	out := &listops.Result{Op: fmt.Sprintf("detached-list-%016x", time.Now().UnixNano())}
	fail := func(state, why string) *listops.Result { out.State = state; out.Why = why; return out }
	if j.Gate() != nil {
		return fail("blocked", "journal_blocked")
	}
	if allowed(op.Group) != nil {
		return fail("refused", "local_reference_unverified")
	}
	raw, before, e := b.Snapshot(ctx)
	out.Reads++
	if e != nil {
		return fail("refused", "native_inventory_unverified")
	}
	if expectedPre != "" && raw != expectedPre {
		return fail("refused", "expected_preimage_changed")
	}
	cmds, e := detachedListPlan(before, op)
	if e != nil {
		return fail("refused", e.Error())
	}
	if len(cmds) == 0 {
		return fail("unchanged", "")
	}
	out.Steps = cmds
	expected := before.Clone()
	var undo []string
	for _, c := range cmds {
		if e = expected.Apply(c); e != nil {
			return fail("refused", "invalid_plan")
		}
		if strings.HasPrefix(c, "no ") {
			undo = append([]string{strings.TrimPrefix(c, "no ")}, undo...)
		} else {
			undo = append([]string{"no " + c}, undo...)
		}
	}
	area := "group:" + op.Group
	route := "route:" + op.Group
	if op.Kind == "delete" {
		undo = []string{"object-group fqdn " + op.Group}
		for _, line := range before.Groups[op.Group].Lines {
			undo = append(undo, "object-group fqdn "+op.Group+" "+line)
		}
	}
	check := func(rawNow string, m *ndm.Model) bool {
		return m != nil && sameLifecycleScope(expected, m) && m.Fingerprint(area) == expected.Fingerprint(area) && m.Fingerprint(route) == expected.Fingerprint(route) && detachedOutside(raw, op.Group) == detachedOutside(rawNow, op.Group) && (m.Groups[op.Group] == nil || m.GroupHasNoReferences(op.Group)) && allowed(op.Group) == nil
	}
	// Re-read independent persisted state just before WAL and dispatch.
	second, _, e := b.Snapshot(ctx)
	out.Reads++
	if e != nil || second != raw || allowed(op.Group) != nil || ctx.Err() != nil {
		return fail("refused", "inventory_changed")
	}
	if e := j.Begin(journal.Pending{Op: out.Op, RequireSaveProof: true, Commands: cmds, Undo: undo, Pre: map[string]string{area: before.Fingerprint(area), route: before.Fingerprint(route)}, Post: map[string]string{area: expected.Fingerprint(area), route: expected.Fingerprint(route)}}); e != nil {
		return fail("blocked", "journal_blocked")
	}
	unknown := func() *listops.Result {
		_ = j.Finish(out.Op, journal.Outcome{State: "unknown", Reason: "detached list save/readback unverified"})
		return fail("unknown", "native_operation_unconfirmed")
	}
	ack, e := b.Send(cmds)
	out.Batches++
	if e != nil || !nativeLifecycleAck(ack, cmds) {
		return unknown()
	}
	run, m, e := b.Running(ctx)
	out.Reads++
	if e != nil || !check(run, m) {
		return unknown()
	}
	save := []string{"system configuration save"}
	ack, e = b.Send(save)
	out.Batches++
	if e != nil || !nativeLifecycleAck(ack, save) {
		return unknown()
	}
	saved, m, e := b.Snapshot(ctx)
	out.Reads++
	if e != nil || !check(saved, m) {
		return unknown()
	}
	if e = j.Finish(out.Op, journal.Outcome{State: "done", Reason: "independent saved configuration verified", Saved: true, Applied: len(cmds)}); e != nil {
		return unknown()
	}
	return fail("changed", "")
}
