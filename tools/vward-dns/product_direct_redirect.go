package main

import "strings"

// Read-only evidence. A loaded target/match is not a successful packet path,
// timeout implementation or permission to write a rule. Absence can also mean
// a module is not loaded yet. NAT REDIRECT by itself cannot guarantee recovery:
// existing conntrack mappings are not revoked when a match/set entry expires.
// A future admission must test a per-packet expiring gate and independently
// prove native names, selected exits and FQDN learning before enabling it.
type directRedirectFamily struct {
	TProxy   string `json:"tproxy_target"`
	SetMatch string `json:"set_match"`
}
type directRedirectObservation struct {
	IPv4           directRedirectFamily `json:"ipv4"`
	IPv6           directRedirectFamily `json:"ipv6"`
	LeaseExpiry    string               `json:"lease_expiry"`
	NonNATPath     string               `json:"non_nat_path"`
	NativeLearning string               `json:"native_learning"`
	Reason         string               `json:"reason"`
}

func observeLoadedModule(path, name string, read func(string, int) (string, error)) string {
	v, e := read(path, 65536)
	if e != nil || len(v) > 65536 || v != "" && !strings.HasSuffix(v, "\n") {
		return "unavailable"
	}
	seen := false
	for _, line := range strings.Split(strings.TrimSuffix(v, "\n"), "\n") {
		if line == "" && v == "" {
			continue
		}
		if len(line) == 0 || len(line) > 64 {
			return "unavailable"
		}
		for _, c := range line {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
				return "unavailable"
			}
		}
		if line == name {
			seen = true
		}
	}
	if seen {
		return "observed_loaded"
	}
	return "not_observed_loaded"
}
func observeDirectRedirect(read func(string, int) (string, error)) directRedirectObservation {
	f := func(prefix string) directRedirectFamily {
		return directRedirectFamily{observeLoadedModule("/proc/net/"+prefix+"_targets", "TPROXY", read), observeLoadedModule("/proc/net/"+prefix+"_matches", "set", read)}
	}
	v := directRedirectObservation{IPv4: f("ip_tables"), IPv6: f("ip6_tables"), LeaseExpiry: "unverified", NonNATPath: "unverified", NativeLearning: "unverified", Reason: "non_nat_lease_and_native_learning_unverified"}
	for _, a := range []directRedirectFamily{v.IPv4, v.IPv6} {
		if a.TProxy != "observed_loaded" || a.SetMatch != "observed_loaded" {
			v.Reason = "tproxy_or_set_match_not_observed"
			break
		}
	}
	return v
}
