// Package domaininventory observes one Keenetic FQDN scope without authority
// to modify configuration. The installed worker reuses its existing narrow read for aggregate observation; on-demand review is separate.
package domaininventory

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
)

const (
	maxBytes     = 512 << 10
	maxLine      = 8 << 10
	maxLines     = 16384
	totalTimeout = 7 * time.Second
)

var (
	errLimit     = errors.New("bounded read exceeded")
	errShape     = errors.New("unverified configuration frame")
	name         = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$")
	commandError = regexp.MustCompile("(?i)^(?:[a-z0-9_]+::)+[a-z0-9_]+[[:space:]]+(?:error|failed|warning)\\b")
)

type view string

const (
	running view = "running"
	startup view = "startup"
)

type reader func(context.Context, view) ([]byte, error)

type Scope struct {
	Declared      bool `json:"declared"`
	Includes      int  `json:"includes"`
	Excludes      int  `json:"excludes"`
	RouteMentions int  `json:"native_route_mentions"`
	OtherMentions int  `json:"other_text_mentions"`
}

type Receipt struct {
	State              string `json:"state"`
	Reason             string `json:"reason,omitempty"`
	Running            *Scope `json:"running,omitempty"`
	Startup            *Scope `json:"startup,omitempty"`
	CompleteReferences bool   `json:"complete_references"`
	WriteAuthorized    bool   `json:"write_authorized"`
}

type observed struct {
	scope Scope
	image [sha256.Size]byte
}

func hold(reason string) Receipt {
	return Receipt{State: "hold", Reason: reason}
}

// ReadOnly invokes only the documented read verbs. Whatever is returned,
// reference authority remains false: the text omits external/runtime links.
func ReadOnly(ctx context.Context, group string) Receipt {
	return collect(ctx, group, execReader("/bin/ndmc"))
}

func collect(ctx context.Context, group string, read reader) Receipt {
	if !name.MatchString(group) {
		return hold("invalid_scope")
	}
	ctx, cancel := context.WithTimeout(ctx, totalTimeout)
	defer cancel()
	get := func(v view) (observed, string) {
		if ctx.Err() != nil {
			return observed{}, string(v) + "_timeout"
		}
		b, e := read(ctx, v)
		switch {
		case errors.Is(e, context.DeadlineExceeded), errors.Is(e, context.Canceled), ctx.Err() != nil:
			return observed{}, string(v) + "_timeout"
		case errors.Is(e, errLimit):
			return observed{}, string(v) + "_limit"
		case e != nil:
			return observed{}, string(v) + "_unavailable"
		}
		x, e := summarize(b, group)
		if ctx.Err() != nil {
			return observed{}, string(v) + "_timeout"
		}
		if errors.Is(e, errLimit) {
			return observed{}, string(v) + "_limit"
		}
		if e != nil {
			return observed{}, string(v) + "_bad_shape"
		}
		return x, ""
	}
	r, why := get(running)
	if why != "" {
		return hold(why)
	}
	s, why := get(startup)
	if why != "" {
		return hold(why)
	}
	r2, why := get(running)
	if why != "" {
		return hold(why)
	}
	if r.image != r2.image {
		return hold("running_changed")
	}
	if r.image != s.image {
		return hold("running_startup_differ")
	}
	if !r.scope.Declared || !s.scope.Declared {
		return hold("scope_not_observed")
	}
	// Digest equality establishes two readbacks agreed, not that no other
	// clients can refer to this name or that a route actually forwards.
	return Receipt{State: "observed_equal", Running: &r.scope, Startup: &s.scope}
}

func summarize(raw []byte, group string) (observed, error) {
	x := observed{}
	if len(raw) > maxBytes {
		return x, errLimit
	}
	b := bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
	if !utf8.Valid(b) {
		return x, errShape
	}
	for _, c := range b {
		if c < 32 && c != '\n' && c != '\t' || c == 127 {
			return x, errShape
		}
	}
	// The CLI examples show an identifying header and section separators.
	// These are a structural sanity check, never an authoritative EOF.
	if !bytes.HasPrefix(b, []byte("! $$$ Model: ")) || !bytes.HasSuffix(b, []byte("\n!\n")) {
		return x, errShape
	}
	rawText := string(b)
	lines := strings.Split(rawText, "\n")
	if len(lines) > maxLines {
		return x, errLimit
	}
	var version, agent, system, iface bool
	topSeen := false
	names := map[string]bool{}
	for _, l := range lines {
		if len(l) > maxLine {
			return x, errLimit
		}
		v := strings.TrimSpace(l)
		low := strings.ToLower(v)
		if commandError.MatchString(v) || strings.HasPrefix(low, "unknown command") || strings.HasPrefix(low, "access denied") ||
			strings.HasPrefix(low, "error:") || strings.HasPrefix(low, "--more--") || strings.HasPrefix(low, "...") {
			return x, errShape
		}
		if v == "" {
			continue
		}
		if strings.HasPrefix(v, "!") {
			if !topSeen {
				version = version || strings.HasPrefix(v, "! $$$ Version: ")
				agent = agent || strings.HasPrefix(v, "! $$$ Agent: ")
			}
			continue
		}
		if l[0] == ' ' || l[0] == '\t' {
			continue
		}
		topSeen = true
		f := strings.Fields(l)
		switch {
		case len(f) == 1 && f[0] == "system":
			system = true
		case len(f) >= 2 && f[0] == "interface":
			iface = true
		case len(f) >= 2 && f[0] == "object-group" && f[1] == "fqdn":
			if len(f) != 3 || !name.MatchString(f[2]) {
				return x, errShape
			}
			k := strings.ToLower(f[2])
			if names[k] || len(names) >= 1024 {
				return x, errShape
			}
			names[k] = true
		}
	}
	if !version || !agent || !system || !iface {
		return x, errShape
	}
	m := ndm.ParseRunning(rawText)
	if !m.Read["groups"] || !m.Read["routes"] || len(m.Groups) != len(names) {
		return x, errShape
	}
	for n, g := range m.Groups {
		if strings.EqualFold(n, group) {
			if len(g.Other) != 0 || len(g.Include)+len(g.Exclude) > 300 {
				return x, errShape
			}
			x.scope.Declared = true
			x.scope.Includes = len(g.Include)
			x.scope.Excludes = len(g.Exclude)
		}
	}
	for _, r := range m.Routes {
		if strings.EqualFold(r.Group, group) {
			x.scope.RouteMentions++
		}
	}
	// Catch possible references beyond dns-proxy (e.g. OPKG and future
	// unknown commands). Some are false positives, and there is no proof
	// this text includes VWARD/RCI runtime consumers. Never authorize a write.
	hits := 0
	for _, f := range strings.FieldsFunc(rawText, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.')
	}) {
		if strings.EqualFold(f, group) {
			hits++
		}
	}
	if x.scope.Declared {
		hits--
	}
	if hits < x.scope.RouteMentions {
		return x, errShape
	}
	x.scope.OtherMentions = hits - x.scope.RouteMentions
	x.image = sha256.Sum256(b)
	return x, nil
}

// NativeSavedConfiguration reads only the installed firmware's saved config.
// Never use a successful save acknowledgement as its substitute.
func NativeSavedConfiguration(ctx context.Context) (string, error) {
	b, e := execReader("/bin/ndmc")(ctx, startup)
	if e != nil {
		return "", e
	}
	return validNativeFrame(b)
}

// NativeConfigurationPair reads two complete RCI running frames bracketing
// an independent native flash read. No retained raw config or credentials.
// Strict frame equality is intentional: unknown formatting or truncation is a hold.
func NativeConfigurationPair(ctx context.Context, full func() (string, error)) (string, error) {
	return nativeConfigurationPair(ctx, full, execReader("/bin/ndmc"))
}
func nativeConfigurationPair(ctx context.Context, full func() (string, error), read reader) (string, error) {
	get := func() (string, error) {
		raw, e := full()
		if e != nil {
			return "", e
		}
		return validNativeFrame([]byte(raw))
	}
	a, e := get()
	if e != nil {
		return "", e
	}
	saved, e := read(ctx, startup)
	if e != nil {
		return "", e
	}
	b, e := validNativeFrame(saved)
	if e != nil {
		return "", e
	}
	c, e := get()
	if e != nil {
		return "", e
	}
	if a != b || b != c {
		return "", errShape
	}
	return a, nil
}
func validNativeFrame(raw []byte) (string, error) {
	b := bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
	if _, e := summarize(b, "VwardNativeInventorySentinel"); e != nil {
		return "", e
	}
	return string(b), nil
}
