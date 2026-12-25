package domaininventory

import (
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"os/exec"
	"strings"
	"time"
)

// GlobalChainAssessment describes the old stock-front / single upstream design,
// without asserting ownership from a matching endpoint. A firmware-supported
// independent fallback and FQDN handoff have not yet been established.
type GlobalChainAssessment struct {
	State                   string `json:"state"`
	Reason                  string `json:"reason"`
	Endpoint                string `json:"endpoint"`
	RunningSavedVerified    bool   `json:"running_saved_verified"`
	ExactGlobalRows         int    `json:"exact_global_rows"`
	ScopedOrForeignRows     int    `json:"scoped_or_foreign_rows"`
	OtherNativeDNS          bool   `json:"other_native_dns"`
	NativePort53Observed    bool   `json:"native_port53_observed"`
	NativePort53Configured  bool   `json:"native_port53_configured"`
	ProviderSourcesObserved bool   `json:"provider_sources_observed"`
	ProviderPathVerified    bool   `json:"provider_path_verified"`
	OwnershipVerified       bool   `json:"ownership_verified"`
	RecoveryAction          string `json:"recovery_action"`
	WriteAuthorized         bool   `json:"write_authorized"`
}

const globalChainEndpoint = "127.0.0.1:65155"

func assessGlobalChain(ctx context.Context, pair func(context.Context) (string, error), ports func(context.Context) (string, error), provider func(context.Context) (frontDHCP, error)) GlobalChainAssessment {
	return assessGlobalChainAt(ctx, globalChainEndpoint, pair, ports, provider)
}

func assessGlobalChainAt(ctx context.Context, endpoint string, pair func(context.Context) (string, error), ports func(context.Context) (string, error), provider func(context.Context) (frontDHCP, error)) GlobalChainAssessment {
	out := GlobalChainAssessment{State: "hold", Reason: "running_saved_unverified", Endpoint: endpoint, RecoveryAction: "preserve_native"}
	ep, err := netip.ParseAddrPort(endpoint)
	if err != nil || ep.String() != endpoint || ep.Port() != 65155 || !ep.Addr().Is4() || (!ep.Addr().IsPrivate() && endpoint != globalChainEndpoint) {
		out.Reason = "invalid_endpoint"
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	raw, e := pair(ctx)
	if e != nil {
		return out
	}
	if _, e = validNativeFrame([]byte(raw)); e != nil {
		return out
	}
	out.RunningSavedVerified = true
	section := ""
	for _, line := range strings.Split(raw, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		outer := line[0] != ' ' && line[0] != '\t'
		if outer {
			section = ""
			if len(f) == 1 && f[0] == "dns-proxy" {
				section = "dns"
			}
		}
		if len(f) >= 2 && f[0] == "ip" && f[1] == "name-server" {
			if outer && len(f) == 3 && f[2] == endpoint {
				out.ExactGlobalRows++
			} else {
				out.ScopedOrForeignRows++
			}
		} else if strings.Contains(line, "name-server") && f[0] != "!" {
			// Includes negation, IPv6 and unknown scoped forms. Never infer absence.
			out.OtherNativeDNS = true
		}
		if len(f) >= 2 && ((f[0] == "opkg" && f[1] == "dns-override") || (f[0] == "ip" && f[1] == "policy") || (f[0] == "dns-proxy" && f[1] != "")) {
			out.OtherNativeDNS = true
		}
		if section == "dns" && !outer && f[0] != "route" && f[0] != "rebind-protect" && f[0] != "!" {
			out.OtherNativeDNS = true
		}
	}
	p, e := ports(ctx)
	out.NativePort53Configured = e == nil && stockPorts53(p)
	// CLI config is not independent listener/inode ownership evidence.
	_, e = provider(ctx)
	out.ProviderSourcesObserved = e == nil
	switch {
	case out.ExactGlobalRows > 1:
		out.Reason = "duplicate_global_row"
	case out.ScopedOrForeignRows > 0 || out.OtherNativeDNS:
		out.Reason = "mixed_or_foreign_native_dns"
	case !out.NativePort53Configured:
		out.Reason = "stock_port53_config_unverified"
	case out.ExactGlobalRows == 1:
		out.Reason = "existing_global_row_ownership_and_fallback_unverified"
	case !out.ProviderSourcesObserved:
		out.Reason = "provider_sources_unverified"
	default:
		out.Reason = "native_fallback_and_fqdn_contract_unverified"
	}
	return out
}

func stockPorts53(raw string) bool {
	tcp, udp := 0, 0
	for _, l := range strings.Split(raw, "\n") {
		f := strings.Fields(l)
		if len(f) == 0 {
			continue
		}
		low := strings.ToLower(l)
		if strings.Contains(low, "error:") || strings.Contains(low, "error[") || strings.Contains(low, "warning:") || strings.Contains(low, "--more--") || strings.Contains(low, "unknown command") {
			return false
		}
		switch f[0] {
		case "dns_tcp_port", "dns_udp_port":
			if len(f) != 3 || f[1] != "=" || f[2] != "53" {
				return false
			}
			if f[0] == "dns_tcp_port" {
				tcp++
			} else {
				udp++
			}
		}
	}
	return tcp == 1 && udp == 1
}
func readStockPorts(ctx context.Context) (string, error) {
	c, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(c, "/bin/ndmc", "-c", "show dns-proxy")
	var out limitedOutput
	var diag errorOutput
	cmd.Stdout = &out
	cmd.Stderr = &diag
	cmd.WaitDelay = 250 * time.Millisecond
	if e := cmd.Run(); e != nil || c.Err() != nil || out.over || diag.seen {
		return "", errShape
	}
	return out.buf.String(), nil
}
func ExistingGlobalChainAssessment(ctx context.Context) GlobalChainAssessment {
	return assessGlobalChain(ctx, func(c context.Context) (string, error) {
		return NativeConfigurationPair(c, func() (string, error) { return NativeRunningConfiguration(c) })
	}, readStockPorts, readFrontDHCP)
}

// ExistingGlobalChainAssessmentLAN evaluates an explicitly selected native LAN
// endpoint. This is diagnostic only: a matching row, local interface and
// listening native port do not establish forwarding, TTL handoff or fallback.
func ExistingGlobalChainAssessmentLAN(ctx context.Context, segment, address string) GlobalChainAssessment {
	ip, err := netip.ParseAddr(address)
	out := GlobalChainAssessment{State: "hold", Reason: "lan_endpoint_unverified", RecoveryAction: "preserve_native"}
	if err != nil || !ip.Is4() || !ip.IsPrivate() || ip.String() != address || !frontSegment.MatchString(segment) {
		return out
	}
	out.Endpoint = netip.AddrPortFrom(ip, 65155).String()
	ctx, cancel := context.WithTimeout(ctx, 22*time.Second)
	defer cancel()
	if frontPrivateLANDevice(ctx, segment, ip) == "" {
		return out
	}
	return assessGlobalChainAt(ctx, out.Endpoint, func(c context.Context) (string, error) {
		return NativeConfigurationPair(c, func() (string, error) { return NativeRunningConfiguration(c) })
	}, readStockPorts, readFrontDHCP)
}

// Independent current native segment identity and kernel assignment, not a
// statement about DNS forwarding or whether the segment has IPv6 clients.
func frontPrivateLANDevice(ctx context.Context, segment string, ip netip.Addr) string {
	if !frontSegment.MatchString(segment) || !ip.Is4() || !ip.IsPrivate() {
		return ""
	}
	b, err := frontRCI(ctx, "show/interface/system-name", segment)
	if err != nil {
		return ""
	}
	var dev string
	if json.Unmarshal(b, &dev) != nil {
		var names map[string]any
		if json.Unmarshal(b, &names) != nil {
			return ""
		}
		a, _ := names["system-name"].(string)
		c, _ := names["name"].(string)
		if a != "" && c != "" && a != c {
			return ""
		}
		dev = a
		if dev == "" {
			dev = c
		}
	}
	if !frontDev.MatchString(dev) {
		return ""
	}
	b, err = frontRCI(ctx, "show/interface", segment)
	if err != nil {
		return ""
	}
	var state struct {
		State    string `json:"state"`
		Link     string `json:"link"`
		Security string `json:"security-level"`
	}
	if json.Unmarshal(b, &state) != nil || state.State != "up" || state.Link != "up" || state.Security != "private" {
		return ""
	}
	i, err := net.InterfaceByName(dev)
	if err != nil || i.Flags&net.FlagUp == 0 || i.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 || len(i.HardwareAddr) != 6 {
		return ""
	}
	aa, err := i.Addrs()
	if err != nil {
		return ""
	}
	matches := 0
	for _, a := range aa {
		if p, e := netip.ParsePrefix(a.String()); e == nil && p.Addr() == ip && p.Bits() >= 16 && p.Bits() <= 30 {
			matches++
		}
	}
	if matches != 1 {
		return ""
	}
	return dev
}

// LegacyEndpointScope supplies the existing AGH guard only the exact matching
// rows from a bounded complete running frame; no narrow presentation converter,
// no retained raw config, no credentials. Absence and duplicate rows are distinct.
func LegacyEndpointScope(ctx context.Context, endpoint string) ([]string, error) {
	raw, e := NativeRunningConfiguration(ctx)
	if e != nil {
		return nil, e
	}
	return legacyEndpointRows(raw, endpoint)
}
func legacyEndpointRows(raw, endpoint string) ([]string, error) {
	ep, e := netip.ParseAddrPort(endpoint)
	if e != nil || !ep.Addr().Is4() || ep.String() != endpoint || ep.Port() == 0 || ep.Port() == 53 || ep.Port() == 65153 || ep.Port() == 65154 || ep.Port() == 65155 {
		return nil, errShape
	}
	if _, e = validNativeFrame([]byte(raw)); e != nil {
		return nil, e
	}
	result := []string{}
	for _, line := range strings.Split(raw, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 || f[0] == "!" {
			continue
		}
		if len(f) >= 3 && f[0] == "ip" && f[1] == "name-server" {
			actual, err := netip.ParseAddrPort(f[2])
			if err != nil {
				if _, addrErr := netip.ParseAddr(f[2]); addrErr != nil {
					return nil, errShape
				}
				continue // Explicit bare IP denotes the ordinary port 53.
			}
			if actual != ep {
				continue
			}
			if line[0] == ' ' || line[0] == '\t' || f[2] != endpoint || len(f) > 4 || (len(f) == 4 && !hostOK(f[3])) {
				return nil, errShape
			}
			result = append(result, strings.Join(f, " "))
		} else if strings.Contains(line, endpoint) && strings.Contains(line, "name-server") {
			return nil, errShape
		}
	}
	return result, nil
}
