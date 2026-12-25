package domaininventory

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"net"
	"net/netip"
	"net/url"
	"os/exec"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// FrontPlan is private controller input. It observes native config only; the
// owner-defined profile is never created, modified, assigned or saved here.
type FrontPlan struct {
	State              string   `json:"state"`
	Reason             string   `json:"reason,omitempty"`
	ConfigSHA          string   `json:"config_sha256,omitempty"`
	Ordinary           string   `json:"ordinary,omitempty"`
	OrdinaryServers    []string `json:"ordinary_servers,omitempty"`
	OrdinaryDevice     string   `json:"ordinary_device,omitempty"`
	VPNTunnel          string   `json:"vpn_tunnel,omitempty"`
	VPNDevice          string   `json:"vpn_device,omitempty"`
	Zones              []string `json:"zones"`
	LANDevice          string   `json:"lan_device,omitempty"`
	LANAddress         string   `json:"lan_address,omitempty"`
	ScopeQuery         string   `json:"scope_query,omitempty"`
	ScopeDNSHash       string   `json:"scope_dns_hash,omitempty"`
	ClientPathVerified bool     `json:"client_path_verified"`
	WriteAuthorized    bool     `json:"write_authorized"`
}
type frontRoutes struct {
	tunnel string
	zones  []string
}

var frontTun = regexp.MustCompile(`^OpkgTun[0-9]$`)
var frontDev = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,14}$`)

func parseFrontRoutes(raw, segment, profile string) (frontRoutes, error) {
	return parseFrontRoutesAt(raw, segment, profile, nil, "")
}
func parseFrontRoutesAt(raw, segment, profile string, proof *frontScopedDNS, scope string) (frontRoutes, error) {
	no := errors.New("complete native DNS routes not verified")
	if profile != "" && existingFrontProfile(raw, segment, profile).State != "assigned" {
		return frontRoutes{}, no
	}
	scoped := scope != ""
	if scoped && (profile != "" || proof == nil || proof.digest == "" || proof.query != scope || !frontScopeNameOK(scope) || !frontLocalScopeDisjoint(raw, scope)) {
		return frontRoutes{}, no
	}
	m := ndm.ParseRunning(raw)
	if !m.Read["groups"] || !m.Read["routes"] || !m.Read["doh"] || !m.Read["nameservers"] || len(m.DoH) > 0 || (!scoped && len(m.NameServers) > 0) || len(m.IPRoutes) > 0 || (scoped && m.DNSFilterMayApply) {
		return frontRoutes{}, no
	}
	// Do not overlook a custom policy, legacy DNS/IPv6 resolver or a route row
	// whose exact syntax is not modeled as a global object-group route.
	section := ""
	parsedRoutes := 0
	seenDNS := map[frontScopedRow]bool{}
	for _, l := range strings.Split(raw, "\n") {
		f := strings.Fields(l)
		if len(f) == 0 {
			continue
		}
		if scoped && f[0] != "!" {
			for _, tok := range f {
				if tok == "name-server" {
					if l[0] == ' ' || l[0] == '\t' || !scopedConfigRow(f, proof, scope, seenDNS) {
						return frontRoutes{}, no
					}
				}
			}
		}
		if l[0] != ' ' && l[0] != '\t' {
			section = ""
			if l == "dns-proxy" {
				section = "dns"
			}
			if len(f) >= 2 && ((f[0] == "ip" && f[1] == "policy") || (f[0] == "ipv6" && (f[1] == "route" || f[1] == "name-server"))) {
				return frontRoutes{}, no
			}
		}
		if len(f) >= 2 && f[0] == "ipv6" && (f[1] == "name-server" || f[1] == "route" || f[1] == "address") {
			return frontRoutes{}, no
		}
		if profile == "" && (f[0] == "filter" || (len(f) >= 2 && f[0] == "dns-proxy" && f[1] == "filter")) {
			return frontRoutes{}, no
		}
		if len(f) >= 2 && f[0] == "dns-proxy" && f[1] != "filter" {
			return frontRoutes{}, no
		}
		if section == "dns" {
			if len(f) == 6 && f[0] == "filter" && f[1] == "profile" && f[3] == "dns53" && f[4] == "upstream" && f[5] == "127.0.0.1:65155" && f[2] != profile {
				return frontRoutes{}, no
			}
			if len(f) == 6 && f[0] == "filter" && f[1] == "assign" && f[2] == "interface" && f[3] == "profile" && f[5] == profile && f[4] != segment {
				return frontRoutes{}, no
			}
			switch f[0] {
			case "route":
				if (len(f) != 6 || f[1] != "object-group" || f[4] != "auto" || f[5] != "reject") && !(scoped && len(f) == 5 && f[1] == "object-group" && f[4] == "auto") {
					return frontRoutes{}, no
				}
				parsedRoutes++
			case "dns-proxy", "filter", "rebind-protect":
			default:
				return frontRoutes{}, no
			}
		}
	}
	if parsedRoutes != len(m.Routes) || (scoped && len(seenDNS) != len(m.NameServers)) {
		return frontRoutes{}, no
	}
	out := frontRoutes{zones: []string{}}
	seenGroups := map[string]bool{}
	zones := map[string]bool{}
	for _, r := range m.Routes {
		if !frontTun.MatchString(r.Target) || (scoped && !slices.Contains(m.Interfaces, r.Target)) || (r.Options != "auto reject" && !(scoped && r.Options == "auto")) || seenGroups[r.Group] || (!scoped && out.tunnel != "" && out.tunnel != r.Target) {
			return frontRoutes{}, no
		}
		seenGroups[r.Group] = true
		if !scoped {
			out.tunnel = r.Target
		}
		g := m.Groups[r.Group]
		if g == nil || len(g.Include) == 0 || len(g.Exclude) > 0 || len(g.Other) > 0 || len(g.Include) > 300 {
			return frontRoutes{}, no
		}
		matches, narrower := false, false
		for _, h := range g.Include {
			if !hostOK(h) {
				return frontRoutes{}, no
			}
			if scoped {
				if scope == h || strings.HasSuffix(scope, "."+h) {
					matches = true
				} else if strings.HasSuffix(h, "."+scope) {
					narrower = true
				}
			}
			zones[h] = true
			if len(zones) > 4096 {
				return frontRoutes{}, no
			}
		}
		if scoped {
			if narrower && !matches {
				return frontRoutes{}, no
			}
			if matches {
				if r.Options != "auto reject" || (out.tunnel != "" && out.tunnel != r.Target) {
					return frontRoutes{}, no
				}
				out.tunnel = r.Target
			}
		}
	}
	if scoped {
		if out.tunnel != "" {
			out.zones = append(out.zones, scope)
		}
		return out, nil
	}
	for h := range zones {
		covered := false
		for t := range zones {
			if t != h && strings.HasSuffix(h, "."+t) {
				covered = true
				break
			}
		}
		if !covered {
			out.zones = append(out.zones, h)
			if len(out.zones) > 64 {
				return frontRoutes{}, no
			}
		}
	}
	sort.Strings(out.zones)
	return out, nil
}

type frontDHCP struct {
	address, iface string
	secondary      string
}

func (d frontDHCP) servers() []string {
	if d.secondary == "" {
		return []string{d.address}
	}
	return []string{d.address, d.secondary}
}

func parseFrontDNSRows(raw string, maxRows int) ([]map[string]string, error) {
	no := errors.New("ordinary DHCP DNS sources not verified")
	var rows []map[string]string
	var row map[string]string
	for _, l := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		if l == "server:" {
			if len(rows) == maxRows {
				return nil, no
			}
			row = map[string]string{}
			rows = append(rows, row)
			continue
		}
		k, v, ok := strings.Cut(l, ":")
		if !ok || row == nil {
			return nil, no
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if _, exists := row[k]; exists {
			return nil, no
		}
		switch k {
		case "address", "port", "domain", "global", "service", "interface":
			row[k] = v
		default:
			return nil, no
		}
	}
	return rows, nil
}
func parseFrontDHCP(raw string) (frontDHCP, error) {
	rows, e := parseFrontDNSRows(raw, 2)
	if e != nil {
		return frontDHCP{}, e
	}
	return frontDHCPFromRows(rows)
}
func frontDHCPFromRows(rows []map[string]string) (frontDHCP, error) {
	no := errors.New("ordinary DHCP DNS sources not verified")
	var out frontDHCP
	if len(rows) == 0 {
		return frontDHCP{}, no
	}
	for _, row := range rows {
		iface := row["interface"]
		if row["domain"] != "" || iface == "" || !frontSegment.MatchString(iface) || row["service"] != "Dhcp::Client-"+iface || (out.iface != "" && out.iface != iface) {
			return frontDHCP{}, no
		}
		if _, ok := row["domain"]; !ok {
			return frontDHCP{}, no
		}
		g, e := strconv.ParseUint(row["global"], 10, 32)
		if e != nil || g == 0 {
			return frontDHCP{}, no
		}
		ip, e := netip.ParseAddr(row["address"])
		if e != nil || !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || netip.MustParsePrefix("100.64.0.0/10").Contains(ip) {
			return frontDHCP{}, no
		}
		if row["port"] != "" && row["port"] != "53" {
			return frontDHCP{}, no
		}
		endpoint := netip.AddrPortFrom(ip, 53).String()
		if out.address == endpoint {
			return frontDHCP{}, no
		}
		out.iface = iface
		if out.address == "" {
			out.address = endpoint
		} else {
			out.secondary = endpoint
		}
	}
	return out, nil
}

func readFrontNameServers(ctx context.Context) (string, error) {
	c, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(c, "/bin/ndmc", "-c", "show ip name-server")
	var out limitedOutput
	var diag errorOutput
	cmd.Stdout = &out
	cmd.Stderr = &diag
	cmd.WaitDelay = 250 * time.Millisecond
	if e := cmd.Run(); e != nil || out.over || diag.seen {
		return "", errors.New("ordinary DNS observation unavailable")
	}
	return out.buf.String(), nil
}
func readFrontDHCP(ctx context.Context) (frontDHCP, error) {
	raw, e := readFrontNameServers(ctx)
	if e != nil {
		return frontDHCP{}, e
	}
	return parseFrontDHCP(raw)
}
func frontRCI(ctx context.Context, endpoint, native string) ([]byte, error) {
	if endpoint != "show/interface" && endpoint != "show/interface/system-name" || !frontSegment.MatchString(native) {
		return nil, errShape
	}
	c, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(c, "/opt/bin/curl", "-q", "--noproxy", "*", "--proto", "=http", "--silent", "--show-error", "--fail", "--connect-timeout", "1", "--max-time", "1.3", "--max-filesize", "65536", "--write-out", "\n%{http_code}", "http://127.0.0.1:79/rci/"+endpoint+"?name="+url.QueryEscape(native))
	var out limitedOutput
	var diag errorOutput
	cmd.Stdout = &out
	cmd.Stderr = &diag
	cmd.WaitDelay = 250 * time.Millisecond
	if e := cmd.Run(); e != nil || out.over || diag.seen {
		return nil, errShape
	}
	b := out.buf.Bytes()
	if !bytes.HasSuffix(b, []byte("\n200")) || len(b) > 65540 {
		return nil, errShape
	}
	b = b[:len(b)-4]
	if !uniqueJSON(b) {
		return nil, errShape
	}
	return b, nil
}
func frontKernel(ctx context.Context, native string, vpn bool) (string, error) {
	b, e := frontRCI(ctx, "show/interface/system-name", native)
	if e != nil {
		return "", e
	}
	var dev string
	if json.Unmarshal(b, &dev) != nil {
		var m map[string]any
		if json.Unmarshal(b, &m) != nil {
			return "", errShape
		}
		x, _ := m["system-name"].(string)
		y, _ := m["name"].(string)
		if x != "" && y != "" && x != y {
			return "", errShape
		}
		dev = x
		if dev == "" {
			dev = y
		}
	}
	if !frontDev.MatchString(dev) {
		return "", errShape
	}
	b, e = frontRCI(ctx, "show/interface", native)
	if e != nil {
		return "", e
	}
	var st struct {
		State    string `json:"state"`
		Link     string `json:"link"`
		Security string `json:"security-level"`
		Summary  struct {
			Layer struct {
				Conf string `json:"conf"`
			} `json:"layer"`
		} `json:"summary"`
	}
	if json.Unmarshal(b, &st) != nil || st.State != "up" || st.Link != "up" || st.Summary.Layer.Conf == "disabled" || !vpn && st.Security != "public" {
		return "", errShape
	}
	i, e := net.InterfaceByName(dev)
	if e != nil || i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 || (i.Flags&net.FlagPointToPoint != 0) != vpn {
		return "", errShape
	}
	if !frontIPv4Only(i) {
		return "", errShape
	}
	return dev, nil
}
func frontIPv4Only(i *net.Interface) bool {
	a, e := i.Addrs()
	if e != nil {
		return false
	}
	v4 := false
	for _, r := range a {
		p, e := netip.ParsePrefix(r.String())
		if e != nil {
			return false
		}
		ip := p.Addr()
		if ip.Is4() {
			if ip.IsGlobalUnicast() {
				v4 = true
			}
		} else if !ip.IsLinkLocalUnicast() {
			return false
		}
	}
	return v4
}
func frontLAN(ctx context.Context, native string) bool {
	b, e := frontRCI(ctx, "show/interface/system-name", native)
	if e != nil {
		return false
	}
	var dev string
	if json.Unmarshal(b, &dev) != nil {
		var m map[string]string
		if json.Unmarshal(b, &m) != nil {
			return false
		}
		dev = m["system-name"]
		if dev == "" {
			dev = m["name"]
		}
	}
	if !frontDev.MatchString(dev) {
		return false
	}
	i, e := net.InterfaceByName(dev)
	return e == nil && i.Flags&net.FlagUp != 0 && i.Flags&(net.FlagLoopback|net.FlagPointToPoint) == 0 && frontIPv4Only(i)
}

func ExistingFrontPlan(ctx context.Context, segment, profile string) FrontPlan {
	return existingFrontPlan(ctx, segment, profile, netip.Addr{})
}

// A profileless preview never makes a native binding or claims it exists.
func ExistingFrontLANPlan(ctx context.Context, segment, address string) FrontPlan {
	ip, err := netip.ParseAddr(address)
	if err != nil || !ip.Is4() || !ip.IsPrivate() || ip.String() != address {
		return FrontPlan{State: "hold", Reason: "invalid_lan_address"}
	}
	return existingFrontPlan(ctx, segment, "", ip)
}

// ExistingFrontLANScopePlan is restricted to the explicitly selected public
// name. It cannot be used for a general DNS front or another name.
func ExistingFrontLANScopePlan(ctx context.Context, segment, address, q string) FrontPlan {
	ip, e := netip.ParseAddr(address)
	if e != nil || !ip.Is4() || !ip.IsPrivate() || ip.String() != address || !frontScopeNameOK(q) {
		return FrontPlan{State: "hold", Reason: "invalid_scope_selection"}
	}
	return existingFrontPlanAt(ctx, segment, "", ip, q)
}

func existingFrontPlan(ctx context.Context, segment, profile string, lanIP netip.Addr) FrontPlan {
	return existingFrontPlanAt(ctx, segment, profile, lanIP, "")
}
func existingFrontPlanAt(ctx context.Context, segment, profile string, lanIP netip.Addr, scope string) FrontPlan {
	hold := func(s string) FrontPlan { return FrontPlan{State: "hold", Reason: s} }
	if !frontSegment.MatchString(segment) || (!lanIP.IsValid() && (!name.MatchString(profile) || len(profile) > 32)) || (lanIP.IsValid() && profile != "") {
		return hold("invalid_selection")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var a frontDHCP
	var proof *frontScopedDNS
	var e error
	if scope != "" {
		p, err := readFrontScopedDNS(ctx, scope)
		e = err
		proof = &p
		a = p.dhcp
	} else {
		a, e = readFrontDHCP(ctx)
	}
	if e != nil {
		return hold("ordinary_dhcp_unverified")
	}
	raw, e := NativeConfigurationPair(ctx, func() (string, error) { return NativeRunningConfiguration(ctx) })
	if e != nil {
		return hold("running_saved_unverified")
	}
	routes, e := parseFrontRoutesAt(raw, segment, profile, proof, scope)
	if e != nil {
		return hold("protected_inventory_unverified")
	}
	wan, e := frontKernel(ctx, a.iface, false)
	if e != nil {
		return hold("ordinary_or_lan_interface_unverified")
	}
	lan := ""
	if lanIP.IsValid() {
		lan = frontPrivateLANDevice(ctx, segment, lanIP)
		if lan == "" || lan == wan {
			return hold("ordinary_or_lan_interface_unverified")
		}
	} else if !frontLAN(ctx, segment) {
		return hold("ordinary_or_lan_interface_unverified")
	}
	vpn := ""
	if routes.tunnel != "" {
		vpn, e = frontKernel(ctx, routes.tunnel, true)
		if e != nil || vpn == wan {
			return hold("protected_tunnel_unverified")
		}
	}
	var b frontDHCP
	if scope != "" {
		p, err := readFrontScopedDNS(ctx, scope)
		e = err
		b = p.dhcp
		if err == nil && proof.digest != p.digest {
			return hold("scoped_dns_inventory_changed")
		}
	} else {
		b, e = readFrontDHCP(ctx)
	}
	if e != nil || a != b {
		return hold("ordinary_dhcp_changed")
	}
	wan2, e := frontKernel(ctx, a.iface, false)
	if e != nil || wan2 != wan {
		return hold("ordinary_interface_changed")
	}
	if vpn != "" {
		vpn2, e := frontKernel(ctx, routes.tunnel, true)
		if e != nil || vpn2 != vpn {
			return hold("protected_interface_changed")
		}
	}
	if lanIP.IsValid() && (lan == vpn || frontPrivateLANDevice(ctx, segment, lanIP) != lan) {
		return hold("lan_interface_changed")
	}
	lanAddress := ""
	if lanIP.IsValid() {
		lanAddress = lanIP.String()
	}
	scopeHash := ""
	if proof != nil {
		scopeHash = proof.digest
	}
	return FrontPlan{ScopeQuery: scope, ScopeDNSHash: scopeHash, LANDevice: lan, LANAddress: lanAddress, State: "observed", ConfigSHA: fmt.Sprintf("%x", sha256.Sum256([]byte(raw))), Ordinary: a.address, OrdinaryServers: a.servers(), OrdinaryDevice: wan, VPNTunnel: routes.tunnel, VPNDevice: vpn, Zones: routes.zones}
}
