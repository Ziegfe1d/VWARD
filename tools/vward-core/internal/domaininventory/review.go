package domaininventory

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
)

// Fixed, read-only on-demand sources. Never run this pair as a background scan.
type nativeReader func(context.Context, string) ([]byte, error)
type Member struct {
	State    string `json:"membership"`
	Includes int    `json:"include"`
	Excludes int    `json:"exclude"`
	Routes   int    `json:"global_route_mentions"`
	Other    int    `json:"saved_other_text_mentions"`
}
type Review struct {
	State       string  `json:"state"`
	Reason      string  `json:"reason"`
	Source      *Member `json:"source,omitempty"`
	Destination *Member `json:"destination,omitempty"`
	Refs        bool    `json:"complete_references"`
	Route       bool    `json:"forwarding_verified"`
	Write       bool    `json:"write_authorized"`
}

func held(s string) Review { return Review{State: "hold", Reason: s} }
func readNative(curl, ndmc string) nativeReader {
	return readNativeAt(curl, ndmc, "http://127.0.0.1:79/rci/")
}
func readNativeAt(curl, ndmc, base string) nativeReader {
	return func(ctx context.Context, key string) ([]byte, error) {
		if key == "saved" {
			return execReader(ndmc)(ctx, startup)
		}
		if key != "object-group/fqdn" && key != "dns-proxy" && key != "show/running-config" {
			return nil, errShape
		}
		c, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		defer cancel()
		cmd := exec.CommandContext(c, curl, "-q", "--noproxy", "*", "--proto", "=http", "--silent", "--show-error", "--fail", "--connect-timeout", "1", "--max-time", "1.3", "--max-filesize", "524288", "--write-out", "\n%{http_code}", base+key)
		cmd.WaitDelay = 250 * time.Millisecond
		var out limitedOutput
		var diag errorOutput
		cmd.Stdout = &out
		cmd.Stderr = &diag
		e := cmd.Run()
		if out.over {
			return nil, errLimit
		}
		if c.Err() != nil {
			return nil, c.Err()
		}
		if e != nil || diag.seen {
			return nil, errShape
		}
		b := out.buf.Bytes()
		if !bytes.HasSuffix(b, []byte("\n200")) {
			return nil, errShape
		}
		return b[:len(b)-4], nil
	}
}

type scopeImage struct {
	name, desc         string
	includes, excludes []string
	routes             []ndm.Route
}

func (a scopeImage) same(b scopeImage) bool {
	return a.name == b.name && a.desc == b.desc && slices.Equal(a.includes, b.includes) && slices.Equal(a.excludes, b.excludes) && slices.Equal(a.routes, b.routes)
}
func makeImage(m *ndm.Model, g string) (scopeImage, bool) {
	var v scopeImage
	seen := false
	for k, x := range m.Groups {
		if !strings.EqualFold(k, g) {
			continue
		}
		if seen || x == nil || len(x.Other) != 0 || len(x.Include)+len(x.Exclude) > 300 {
			return v, false
		}
		seen = true
		v = scopeImage{name: k, desc: x.Description, includes: x.Include, excludes: x.Exclude}
		check := map[string]bool{}
		for _, ls := range [][]string{x.Include, x.Exclude} {
			for _, h := range ls {
				if !hostOK(h) || check[h] {
					return v, false
				}
				check[h] = true
			}
		}
	}
	for _, r := range m.Routes {
		if strings.EqualFold(r.Group, g) {
			if len(v.routes) >= 300 || r.Group != v.name || !name.MatchString(r.Target) {
				return v, false
			}
			v.routes = append(v.routes, r)
		}
	}
	return v, seen
}
func hostOK(s string) bool {
	if len(s) < 3 || len(s) > 253 || s != strings.ToLower(s) || !strings.Contains(s, ".") || !strings.ContainsAny(s, "abcdefghijklmnopqrstuvwxyz") {
		return false
	}
	for _, x := range strings.Split(s, ".") {
		if len(x) == 0 || len(x) > 63 || x[0] == '-' || x[len(x)-1] == '-' {
			return false
		}
		for _, r := range x {
			if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
				return false
			}
		}
	}
	return true
}
func inspectMember(v scopeImage, h string, n int) *Member {
	m := &Member{State: "not_observed", Includes: len(v.includes), Excludes: len(v.excludes), Routes: len(v.routes), Other: n}
	if h == "" {
		m.State = "not_requested"
		return m
	}
	for _, r := range v.excludes {
		if r == h || strings.HasSuffix(h, "."+r) || strings.HasSuffix(r, "."+h) {
			m.State = "explicit_exclusion_overlap"
			return m
		}
	}
	for _, r := range v.includes {
		if r == h {
			m.State = "exact"
			return m
		}
		if strings.HasSuffix(h, "."+r) {
			m.State = "parent_covers"
		}
	}
	return m
}

// Only complete unambiguous JSON frames can participate; never turn a missing
// or unreadable scope into an empty list. Unknown target fields are a HOLD.
func uniqueJSON(b []byte) bool {
	if len(b) == 0 || len(b) > maxBytes {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(b))
	n := 0
	var item func(int) bool
	item = func(depth int) bool {
		n++
		if n > 65536 || depth > 16 {
			return false
		}
		t, e := d.Token()
		if e != nil {
			return false
		}
		z, ok := t.(json.Delim)
		if !ok {
			return true
		}
		if z != '{' && z != '[' {
			return false
		}
		seen := map[string]bool{}
		for d.More() {
			if z == '{' {
				k, e := d.Token()
				s, ok := k.(string)
				if e != nil || !ok || seen[s] {
					return false
				}
				seen[s] = true
			}
			if !item(depth + 1) {
				return false
			}
		}
		end, e := d.Token()
		return e == nil && (z == '[' && end == json.Delim(']') || z == '{' && end == json.Delim('}'))
	}
	return item(0) && d.Decode(new(any)) == io.EOF
}
func selected(g string, n []string) bool {
	for _, k := range n {
		if strings.EqualFold(g, k) {
			return true
		}
	}
	return false
}
func listValue(x any) []any {
	if xs, ok := x.([]any); ok {
		return xs
	}
	if x == nil {
		return nil
	}
	return []any{x}
}
func strictNarrow(groups, dns []byte, n []string) ([]scopeImage, error) {
	if !uniqueJSON(groups) || !uniqueJSON(dns) {
		return nil, errShape
	}
	var gs, ds map[string]any
	if json.Unmarshal(groups, &gs) != nil || gs == nil || json.Unmarshal(dns, &ds) != nil || ds == nil {
		return nil, errShape
	}
	if len(gs) == 1 {
		if inner, ok := gs["fqdn"].(map[string]any); ok {
			gs = inner
		}
	}
	if len(gs) > 1024 {
		return nil, errLimit
	}
	for k, raw := range gs {
		if !selected(k, n) {
			continue
		}
		row, ok := raw.(map[string]any)
		if !ok {
			return nil, errShape
		}
		for prop, v := range row {
			switch prop {
			case "description":
				if _, ok := v.(string); !ok {
					return nil, errShape
				}
			case "include", "exclude":
				if v == nil {
					return nil, errShape
				}
				for _, a := range listValue(v) {
					if s, ok := a.(string); ok && hostOK(strings.ToLower(s)) {
						continue
					}
					addr, ok := a.(map[string]any)
					if !ok || len(addr) != 1 {
						return nil, errShape
					}
					s, ok := addr["address"].(string)
					if !ok || !hostOK(strings.ToLower(s)) {
						return nil, errShape
					}
				}
			default:
				return nil, errShape
			}
		}
	}
	if ds["route"] == nil {
		return nil, errShape
	} // missing vs zero is not interchangeable
	for _, x := range listValue(ds["route"]) {
		row, ok := x.(map[string]any)
		if !ok {
			return nil, errShape
		}
		g, ok := row["object-group"].(string)
		if !ok {
			return nil, errShape
		}
		if !selected(g, n) {
			continue
		}
		target, ok := row["interface"].(string)
		if !ok || !name.MatchString(target) {
			return nil, errShape
		}
		for k, v := range row {
			switch k {
			case "object-group", "interface":
				if _, ok := v.(string); !ok {
					return nil, errShape
				}
			case "auto", "reject":
				if _, ok := v.(bool); !ok {
					return nil, errShape
				}
			default:
				return nil, errShape
			}
		}
	}
	m := &ndm.Model{Groups: map[string]*ndm.Group{}, Read: map[string]bool{}}
	if ndm.GroupsFromRCI(groups, m) != nil || ndm.DNSProxyFromRCI(dns, m) != nil {
		return nil, errShape
	}
	out := []scopeImage{}
	for _, k := range n {
		v, ok := makeImage(m, k)
		if !ok {
			return nil, errShape
		}
		out = append(out, v)
	}
	return out, nil
}
func errPart(e error) string {
	if errors.Is(e, context.Canceled) || errors.Is(e, context.DeadlineExceeded) {
		return "timeout"
	}
	if errors.Is(e, errLimit) {
		return "limit"
	}
	return "unverified"
}

// ReviewNative uses fixed loopback RCI GETs and one saved configuration read.
// No live full dump, no native write commands, and no shell input.
func ReviewNative(ctx context.Context, args []string) Review {
	return review(ctx, args, readNative("/opt/bin/curl", "/bin/ndmc"))
}
func review(parent context.Context, args []string, read nativeReader) Review {
	if len(args) != 1 && len(args) != 3 {
		return held("one_list_or_source_destination_domain_required")
	}
	n := args[:1]
	h := ""
	if len(args) == 3 {
		n = args[:2]
		h = args[2]
		if !hostOK(h) || strings.EqualFold(n[0], n[1]) {
			return held("invalid_scope")
		}
	}
	for _, k := range n {
		if !name.MatchString(k) {
			return held("invalid_scope")
		}
	}
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	get := func(key string) ([]byte, error) {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		v, e := read(ctx, key)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if len(v) > maxBytes {
			return nil, errLimit
		}
		return v, e
	}
	current := func() ([]scopeImage, error) {
		g, e := get("object-group/fqdn")
		if e != nil {
			return nil, e
		}
		d, e := get("dns-proxy")
		if e != nil {
			return nil, e
		}
		return strictNarrow(g, d, n)
	}
	a, e := current()
	if e != nil {
		return held("running_" + errPart(e))
	}
	b, e := get("saved")
	if e != nil {
		return held("saved_" + errPart(e))
	}
	m := ndm.ParseRunning(string(b))
	members := []*Member{}
	for i, k := range n {
		obs, e := summarize(b, k)
		if e != nil {
			return held("saved_frame_" + errPart(e))
		}
		v, ok := makeImage(m, k)
		if !ok || !obs.scope.Declared {
			return held("saved_scope_unverified")
		}
		if !v.same(a[i]) {
			return held("saved_scope_differs")
		}
		members = append(members, inspectMember(v, h, obs.scope.OtherMentions))
	}
	a2, e := current()
	if e != nil {
		return held("reread_" + errPart(e))
	}
	for i := range a {
		if !a[i].same(a2[i]) {
			return held("running_changed")
		}
	}
	if e = ctx.Err(); e != nil {
		return held("reread_timeout")
	}
	result := Review{State: "observed", Reason: "reference_and_forwarding_inventory_unverified", Source: members[0]}
	if len(members) == 2 {
		result.Destination = members[1]
	}
	return result
}

// NativeRunningConfiguration bounds the native loopback RCI response before
// decoding it, unlike general full RCI reads. The flash reader and this endpoint
// must refer to the same installed router; no caller-supplied address is used.
func NativeRunningConfiguration(ctx context.Context) (string, error) {
	b, e := readNative("/opt/bin/curl", "/bin/ndmc")(ctx, "show/running-config")
	if e != nil {
		return "", e
	}
	if !uniqueJSON(b) {
		return "", errShape
	}
	x, e := ndm.RunningFromRCI(b)
	if e != nil {
		return "", errShape
	}
	return validNativeFrame([]byte(x))
}
