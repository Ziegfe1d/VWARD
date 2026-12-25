package domaininventory

import (
	"context"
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
	ProviderSourcesObserved bool   `json:"provider_sources_observed"`
	ProviderPathVerified    bool   `json:"provider_path_verified"`
	OwnershipVerified       bool   `json:"ownership_verified"`
	RecoveryAction          string `json:"recovery_action"`
	WriteAuthorized         bool   `json:"write_authorized"`
}

const globalChainEndpoint = "127.0.0.1:65155"

func assessGlobalChain(ctx context.Context, pair func(context.Context) (string, error), ports func(context.Context) (string, error), provider func(context.Context) (frontDHCP, error)) GlobalChainAssessment {
	out := GlobalChainAssessment{State: "hold", Reason: "running_saved_unverified", Endpoint: globalChainEndpoint, RecoveryAction: "preserve_native"}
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
			if outer && len(f) == 3 && f[2] == globalChainEndpoint {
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
	out.NativePort53Observed = e == nil && stockPorts53(p)
	_, e = provider(ctx)
	out.ProviderSourcesObserved = e == nil
	switch {
	case out.ExactGlobalRows > 1:
		out.Reason = "duplicate_global_row"
	case out.ScopedOrForeignRows > 0 || out.OtherNativeDNS:
		out.Reason = "mixed_or_foreign_native_dns"
	case !out.NativePort53Observed:
		out.Reason = "stock_port53_unverified"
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
