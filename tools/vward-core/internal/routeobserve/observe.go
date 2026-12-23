// Package routeobserve obtains a bounded kernel lookup observation. It is not packet
// egress evidence, and never authorizes binding, routes, or an Exclusive receipt.
package routeobserve

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"os/exec"
	"strings"
	"time"
)

type Result struct {
	State              string `json:"state"`
	Reason             string `json:"reason"`
	LookupMatches      bool   `json:"lookup_matches"`
	ClientPathVerified bool   `json:"client_path_verified"`
	WriteAuthorized    bool   `json:"write_authorized"`
}

const outputMax = 4096

type bounded struct{ bytes.Buffer }

func (b *bounded) Write(p []byte) (int, error) {
	if len(p) > outputMax-b.Len() {
		return 0, errors.New("lookup output exceeds bound")
	}
	return b.Buffer.Write(p)
}

func validDev(s string) bool {
	if len(s) == 0 || len(s) > 15 {
		return false
	}
	for _, c := range s {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '.' || c == '-') {
			return false
		}
	}
	return true
}

func assess(raw string, dst, src netip.Addr, dev string) bool {
	if len(raw) == 0 || len(raw) > outputMax || !strings.HasSuffix(raw, "\n") {
		return false
	}
	lines := strings.Split(strings.TrimSuffix(raw, "\n"), "\n")
	if len(lines) > 2 || (len(lines) == 2 && strings.TrimSpace(lines[1]) != "cache") {
		return false
	}
	f := strings.Fields(lines[0])
	if len(f) < 5 || len(f)%2 != 1 || f[0] != dst.String() {
		return false
	}
	seen := map[string]bool{}
	for i := 1; i < len(f); i += 2 {
		k, v := f[i], f[i+1]
		if seen[k] {
			return false
		}
		seen[k] = true
		switch k {
		case "from":
			if v != src.String() {
				return false
			}
		case "dev":
			if v != dev {
				return false
			}
		case "via", "src":
			a, e := netip.ParseAddr(v)
			if e != nil || a.Is4() != dst.Is4() {
				return false
			}
		default:
			return false
		}
	}
	return seen["from"] && seen["dev"]
}

// Read performs two independent, non-mutating RTM_GETROUTE lookups; it never
// supplies oif to force the expected interface. It does not use route test
// (RTM_NEWROUTE on BusyBox), arbitrary binaries, or user-supplied flags.
func Read(ctx context.Context, destination, source, device string) Result {
	hold := func(s string) Result { return Result{State: "hold", Reason: s} }
	dst, e := netip.ParseAddr(destination)
	src, e2 := netip.ParseAddr(source)
	if e != nil || e2 != nil || dst.Is4() != src.Is4() || dst.Is4In6() || src.Is4In6() || dst.Zone() != "" || src.Zone() != "" || !dst.IsGlobalUnicast() || !src.IsGlobalUnicast() || !validDev(device) {
		return hold("invalid_lookup_scope")
	}
	family := "inet6"
	if dst.Is4() {
		family = "inet"
	}
	for i := 0; i < 2; i++ {
		c, cancel := context.WithTimeout(ctx, 2*time.Second)
		var b bounded
		cmd := exec.CommandContext(c, "/opt/sbin/ip", "-f", family, "route", "get", dst.String(), "from", src.String())
		cmd.Env = []string{"LC_ALL=C", "PATH=/opt/bin:/opt/sbin:/bin:/sbin"}
		cmd.Stdout = &b
		cmd.WaitDelay = time.Second
		err := cmd.Run()
		cancel()
		if err != nil {
			return hold("lookup_unavailable")
		}
		if !assess(b.String(), dst, src, device) {
			return hold("lookup_unverified")
		}
	}
	return Result{State: "observed", Reason: "kernel_lookup_only", LookupMatches: true}
}
