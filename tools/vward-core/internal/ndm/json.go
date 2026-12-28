package ndm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
)

// RunningFromRCI: «show running-config» through RCI answers {"message": ["line", ...]}
// (or a bare array of lines, or plain text). Lines are returned as running-config text.
func RunningFromRCI(b []byte) (string, error) {
	b = bytes.TrimSpace(b)
	if len(b) == 0 {
		return "", fmt.Errorf("running-config: empty response")
	}
	var arr []string
	switch b[0] {
	case '{':
		var o map[string]any
		if err := uniqueObject(b, &o); err != nil {
			return "", err
		}
		// The documented configuration body is a message array, not an RCI
		// status/error record. Reject unexpected framing instead of treating it as config.
		if len(o) != 1 {
			return "", fmt.Errorf("running-config: unknown envelope")
		}
		values, ok := o["message"].([]any)
		if !ok {
			return "", fmt.Errorf("running-config: unknown answer shape")
		}
		for _, v := range values {
			line, ok := v.(string)
			if !ok {
				return "", fmt.Errorf("running-config: invalid line")
			}
			arr = append(arr, line)
		}
	case '[':
		if err := json.Unmarshal(b, &arr); err != nil {
			return "", err
		}
	default:
		if json.Valid(b) {
			return "", fmt.Errorf("running-config: invalid scalar response")
		}
		arr = strings.Split(string(b), "\n")
	}
	text := strings.Join(arr, "\n")
	if strings.TrimSpace(text) == "" {
		return "", fmt.Errorf("running-config: empty response")
	}
	for _, r := range text {
		if r < 32 && r != '\t' && r != '\n' && r != '\r' {
			return "", fmt.Errorf("running-config: control character")
		}
	}
	for _, line := range strings.Split(text, "\n") {
		l := strings.ToLower(strings.TrimSpace(line))
		if strings.HasPrefix(l, "error:") || strings.HasPrefix(l, "unknown command") || strings.HasPrefix(l, "access denied") || strings.HasPrefix(l, "--more--") || (strings.Contains(strings.SplitN(l, " ", 2)[0], "::") && strings.Contains(l, " error[")) {
			return "", fmt.Errorf("running-config: command error")
		}
	}
	return strings.TrimRight(text, "\n") + "\n", nil
}

// GroupsFromRCI: GET /rci/object-group/fqdn, the configuration subtree of FQDN groups.
// Accepted shapes (KeeneticOS answers objects keyed by name; a list form is accepted too):
//
//	{"NAME": {"include": [{"address": "a.com"}, ...], "exclude": [...], "description": "..."}}
//	{"fqdn": {...}}            [{"name": "NAME", "include": [...]}]
func GroupsFromRCI(b []byte, m *Model) error {
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	if o, ok := v.(map[string]any); ok {
		if inner, ok := o["fqdn"].(map[string]any); ok && len(o) == 1 {
			v = inner
		}
	}
	add := func(name string, body map[string]any) error {
		if name == "" || body == nil {
			return fmt.Errorf("fqdn groups: invalid group record")
		}
		if _, exists := m.Groups[name]; exists {
			return fmt.Errorf("fqdn groups: duplicate group %s", name)
		}
		g := &Group{Name: name}
		if d, ok := body["description"].(string); ok && d != "" {
			g.Description = d
			if strings.ContainsAny(d, " \t") {
				g.Description = `"` + d + `"`
			}
			g.Lines = append(g.Lines, "description "+g.Description)
		}
		for _, kind := range []string{"include", "exclude"} {
			for _, x := range list(body[kind]) {
				d := strings.ToLower(addr(x))
				if d == "" {
					return fmt.Errorf("fqdn groups: invalid %s in %s", kind, name)
				}
				if kind == "include" {
					g.Include = append(g.Include, d)
				} else {
					g.Exclude = append(g.Exclude, d)
				}
				g.Lines = append(g.Lines, kind+" "+d)
			}
		}
		m.Groups[name] = g
		m.GroupOrder = append(m.GroupOrder, name)
		return nil
	}
	switch t := v.(type) {
	case map[string]any:
		names := make([]string, 0, len(t))
		for k := range t {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, k := range names {
			body, _ := t[k].(map[string]any)
			if err := add(k, body); err != nil {
				return err
			}
		}
	case []any:
		for _, x := range t {
			body, _ := x.(map[string]any)
			name, _ := body["name"].(string)
			if err := add(name, body); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("fqdn groups: unknown answer shape")
	}
	m.Read["groups"] = true
	return nil
}

// DNSProxyFromRCI: GET /rci/dns-proxy, the dns-proxy subtree: its routes and Smart DNS rows.
//
//	{"route": [{"object-group": "G", "interface": "T", "auto": true}, ...],
//	 "https": {"upstream": [{"url": "...", "format": "dnsm", "on": "ISP", "domain": "x"}]}}
func DNSProxyFromRCI(b []byte, m *Model) error {
	delete(m.Read, "routes")
	delete(m.Read, "doh")
	var o map[string]any
	if err := uniqueObject(b, &o); err != nil {
		return err
	}
	for _, key := range []string{"status", "error", "message", "code"} {
		if _, ok := o[key]; ok {
			return fmt.Errorf("dns-proxy status/error envelope")
		}
	}
	if raw, ok := o["route"]; ok && raw == nil {
		return fmt.Errorf("dns-proxy route: unavailable")
	}
	if raw, ok := o["https"]; ok {
		h, valid := raw.(map[string]any)
		if !valid {
			return fmt.Errorf("dns-proxy https: unavailable")
		}
		if v, present := h["upstream"]; present && v == nil {
			return fmt.Errorf("dns-proxy https: upstream unavailable")
		}
	}
	if raw := o["filter"]; raw != nil {
		filter, ok := raw.(map[string]any)
		m.DNSFilterMayApply = !ok || filterConfigPresent(filter["engine"]) || filterConfigPresent(filter["assign"])
	} else {
		m.DNSFilterMayApply = false
	}
	m.Routes, m.DoH = []Route{}, []DoH{}
	seenIndex := map[string]bool{}
	seenGroup := map[string]int{}
	metadataGroup := map[string]bool{}
	for _, x := range list(o["route"]) {
		r, _ := x.(map[string]any)
		for k, v := range r {
			switch k {
			case "object-group", "group", "name", "interface", "target", "gateway":
				if str, ok := v.(string); !ok || str == "" {
					return fmt.Errorf("dns-proxy route: invalid %s", k)
				}
			case "auto", "reject":
				if _, ok := v.(bool); !ok {
					return fmt.Errorf("dns-proxy route: invalid %s", k)
				}
			case "index":
				id, ok := v.(string)
				if !ok || len(id) != 32 {
					return fmt.Errorf("dns-proxy route: invalid index")
				}
				id = strings.ToLower(id)
				for _, c := range id {
					if !strings.ContainsRune("0123456789abcdef", c) {
						return fmt.Errorf("dns-proxy route: invalid index")
					}
				}
				if seenIndex[id] {
					return fmt.Errorf("dns-proxy route: duplicate index")
				}
				seenIndex[id] = true
			case "comment":
				comment, ok := v.(string)
				if !ok || comment != "" {
					return fmt.Errorf("dns-proxy route: unverified comment")
				}
			default:
				return fmt.Errorf("dns-proxy route: unsupported field %s", k)
			}
		}
		for _, keys := range [][]string{{"object-group", "group", "name"}, {"interface", "target", "gateway"}} {
			n := 0
			for _, k := range keys {
				if _, ok := r[k]; ok {
					n++
				}
			}
			if n != 1 {
				return fmt.Errorf("dns-proxy route: ambiguous identity")
			}
		}
		g := str(r, "object-group", "group", "name")
		t := str(r, "interface", "target", "gateway")
		if g == "" || t == "" {
			return fmt.Errorf("dns-proxy route: unknown element shape")
		}
		_, idxPresent := r["index"]
		_, commentPresent := r["comment"]
		hasMeta := idxPresent || commentPresent
		if hasMeta {
			for _, v := range []string{g, t} {
				if len(v) > 64 {
					return fmt.Errorf("dns-proxy route: invalid metadata row identity")
				}
				for _, c := range v {
					if !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_.:-", c) {
						return fmt.Errorf("dns-proxy route: invalid metadata row identity")
					}
				}
			}
		}
		groupKey := strings.ToLower(g)
		seenGroup[groupKey]++
		metadataGroup[groupKey] = metadataGroup[groupKey] || hasMeta
		if metadataGroup[groupKey] && seenGroup[groupKey] > 1 {
			return fmt.Errorf("dns-proxy route: unverified ordered/duplicate metadata group")
		}
		opts := ""
		if b, ok := r["auto"].(bool); ok && b {
			opts = "auto"
		}
		if r["reject"] == true {
			opts = strings.TrimSpace(opts + " reject")
		}
		m.Routes = append(m.Routes, Route{Group: g, Target: t, Options: opts})
	}
	var ups []any
	if h, ok := o["https"].(map[string]any); ok {
		ups = list(h["upstream"])
	}
	for _, x := range ups {
		u, _ := x.(map[string]any)
		url := str(u, "url", "address")
		if url == "" {
			return fmt.Errorf("dns-proxy https: unknown element shape")
		}
		raw := "https upstream " + url
		if f := str(u, "format"); f != "" {
			raw += " " + f
		}
		if on := str(u, "on", "interface"); on != "" {
			raw += " on " + on
		}
		if d := str(u, "domain"); d != "" {
			raw += " domain " + d
		}
		m.DoH = append(m.DoH, parseDoH(raw))
	}
	m.Read["routes"], m.Read["doh"] = true, true
	return nil
}

// uniqueObject rejects duplicate keys, trailing objects, and non-object envelopes:
// json.Unmarshal alone silently prefers the last duplicate, including route data.
func uniqueObject(b []byte, result *map[string]any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	var walk func(int) error
	walk = func(depth int) error {
		if depth > 64 {
			return fmt.Errorf("dns-proxy response exceeds nesting limit")
		}
		t, err := dec.Token()
		if err != nil {
			return err
		}
		switch t {
		case json.Delim('{'):
			seen := map[string]bool{}
			for dec.More() {
				key, err := dec.Token()
				if err != nil {
					return err
				}
				k, ok := key.(string)
				if !ok || seen[k] {
					return fmt.Errorf("dns-proxy duplicate or invalid field")
				}
				seen[k] = true
				if err := walk(depth + 1); err != nil {
					return err
				}
			}
			end, err := dec.Token()
			if err != nil || end != json.Delim('}') {
				return fmt.Errorf("dns-proxy incomplete object")
			}
		case json.Delim('['):
			for dec.More() {
				if err := walk(depth + 1); err != nil {
					return err
				}
			}
			end, err := dec.Token()
			if err != nil || end != json.Delim(']') {
				return fmt.Errorf("dns-proxy incomplete array")
			}
		}
		return nil
	}
	if err := walk(0); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return fmt.Errorf("dns-proxy trailing response")
	}
	if err := json.Unmarshal(b, result); err != nil {
		return err
	}
	if *result == nil {
		return fmt.Errorf("dns-proxy response unavailable")
	}
	return nil
}

// Keenetic can return empty objects for unconfigured assignment subtrees.
func filterConfigPresent(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case string:
		return x != ""
	case map[string]any:
		for _, field := range x {
			if filterConfigPresent(field) {
				return true
			}
		}
		return false
	case []any:
		return len(x) != 0
	default:
		return true
	}
}

func list(v any) []any {
	switch t := v.(type) {
	case []any:
		return t
	case nil:
		return nil
	default:
		return []any{t}
	}
}

func addr(x any) string {
	switch t := x.(type) {
	case string:
		return t
	case map[string]any:
		return str(t, "address", "fqdn", "name", "domain")
	}
	return ""
}

func str(o map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := o[k].(string); ok {
			return s
		}
	}
	return ""
}

// Shape: the structure of a JSON answer without its values (dry-run report: what this
// firmware answers, so a parser can be fixed without sending anyone's data).
func Shape(b []byte, depth int) string {
	var v any
	if json.Unmarshal(b, &v) != nil {
		if len(b) > 40 {
			b = b[:40]
		}
		return fmt.Sprintf("not JSON (%q...)", string(b))
	}
	return shape(v, depth)
}

func shape(v any, depth int) string {
	switch t := v.(type) {
	case map[string]any:
		if depth == 0 {
			return fmt.Sprintf("{%d keys}", len(t))
		}
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		if len(keys) > 6 {
			// Named entries (groups): one sample, keys not shown.
			return fmt.Sprintf("{%d keys, e.g. <name>: %s}", len(keys), shape(t[keys[0]], depth-1))
		}
		var parts []string
		for _, k := range keys {
			parts = append(parts, k+": "+shape(t[k], depth-1))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case []any:
		if len(t) == 0 {
			return "[]"
		}
		return fmt.Sprintf("[%d x %s]", len(t), shape(t[0], depth-1))
	case string:
		return "str"
	case bool:
		return "bool"
	case float64:
		return "num"
	case nil:
		return "null"
	}
	return "?"
}
