package domaininventory

import (
	"context"
	"regexp"
	"strings"
)

// FrontObservation reports configuration, not DNS packet handling. Router/firmware
// profiles are entirely owner-managed. This reader cannot create, alter, remove or save one.
type FrontObservation struct {
	State              string `json:"state"`
	Reason             string `json:"reason,omitempty"`
	ClientPathVerified bool   `json:"client_path_verified"`
	WriteAuthorized    bool   `json:"write_authorized"`
}

var frontSegment = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,62}$`)

func ExistingFrontProfile(ctx context.Context, segment, profile string) FrontObservation {
	if !frontSegment.MatchString(segment) || !name.MatchString(profile) || len(profile) > 32 {
		return FrontObservation{State: "hold", Reason: "invalid_selection"}
	}
	raw, e := NativeConfigurationPair(ctx, func() (string, error) { return NativeRunningConfiguration(ctx) })
	if e != nil {
		return FrontObservation{State: "hold", Reason: "running_saved_unverified"}
	}
	return existingFrontProfile(raw, segment, profile)
}
func existingFrontProfile(raw, segment, profile string) FrontObservation {
	no := func(s string) FrontObservation { return FrontObservation{State: "hold", Reason: s} }
	if _, e := validNativeFrame([]byte(raw)); e != nil {
		return no("unverified_frame")
	}
	section := ""
	ifc, secure, blocks, public, profiles, up, assignment := 0, 0, 0, 0, 0, 0, 0
	exceptions := false
	for _, l := range strings.Split(raw, "\n") {
		f := strings.Fields(l)
		if len(f) == 0 {
			continue
		}
		if l[0] != ' ' && l[0] != '\t' {
			section = ""
			if l == "dns-proxy" {
				section = "dns"
				blocks++
			}
			if len(f) == 2 && f[0] == "interface" && f[1] == segment {
				section = "interface"
				ifc++
			}
			if len(f) >= 4 && f[0] == "ip" && f[1] == "name-server" {
				exceptions = true
			}
			continue
		}
		if section == "interface" && f[0] == "security-level" {
			if len(f) != 2 || (f[1] != "private" && f[1] != "protected") {
				return no("interface_not_private")
			}
			secure++
			continue
		}
		if section != "dns" || f[0] != "filter" {
			continue
		}
		if len(f) < 2 {
			return no("unknown_filter")
		}
		switch f[1] {
		case "engine":
			if len(f) != 3 || f[2] != "public" {
				return no("other_filter_engine")
			}
			public++
		case "profile":
			if len(f) < 3 {
				return no("unknown_filter")
			}
			if !strings.EqualFold(f[2], profile) {
				continue
			}
			if f[2] != profile {
				return no("profile_ambiguous")
			}
			switch {
			case len(f) == 3:
				profiles++
			case len(f) >= 4 && f[3] == "description":
				// Descriptions are not used to identify a listener.
			case len(f) == 6 && f[3] == "dns53" && f[4] == "upstream" && f[5] == "127.0.0.1:65155":
				up++
			default:
				return no("profile_not_exclusive")
			}
		case "assign":
			if len(f) != 6 {
				return no("unknown_assignment")
			}
			if f[2] == "host" {
				exceptions = true
				continue
			}
			if f[2] != "interface" {
				return no("unknown_assignment")
			}
			if strings.EqualFold(f[4], segment) {
				if f[3] != "profile" || f[4] != segment || f[5] != profile {
					return no("different_segment_assignment")
				}
				assignment++
			}
		default:
			return no("unknown_filter_config")
		}
	}
	if ifc != 1 || secure != 1 || blocks != 1 || public != 1 || profiles != 1 || up != 1 || assignment != 1 {
		return no("owner_profile_not_observed")
	}
	if exceptions {
		return FrontObservation{State: "exceptions", Reason: "host_or_scoped_override_observed"}
	}
	return FrontObservation{State: "assigned"}
}
