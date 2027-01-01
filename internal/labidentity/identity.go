// Package labidentity models synthetic laboratory resources. Its plans are
// descriptive values; they never reserve, open, own, or start a resource.
package labidentity

import (
	"errors"
	"fmt"
	"path"
	"strings"
)

// Mode is the explicitly selected component set in a synthetic fixture.
type Mode string

const (
	All Mode = "all"
	VPN Mode = "vpn"
	ADS Mode = "ads"
)

// Request is a value-only description of one synthetic fixture.
type Request struct {
	FixtureRoot string
	RunID       string
	Mode        Mode
	ProbePort   uint16
	ADSPorts    [4]uint16 // BASE, TV, MOBILE, IOT; fixed index
}

type Kind string

const (
	Path  Kind = "path"
	Label Kind = "label"
	Port  Kind = "port"
)

// Resource is a logical fixture entry, not an actual operating-system resource.
type Resource struct {
	Kind   Kind
	Name   string
	Value  string
	Number uint16
}

// Plan contains only validated synthetic descriptions. Its zero value is invalid.
type Plan struct {
	request   Request
	resources []Resource
}

// ErrHold indicates that the requested lab identity was not confirmed.
var ErrHold = errors.New("HOLD: lab identity not confirmed")

// Resources returns a defensive copy in canonical order.
func (p Plan) Resources() []Resource {
	return append([]Resource(nil), p.resources...)
}

func validID(s string) bool {
	if len(s) == 0 || len(s) > 24 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		alphaNum := c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
		if !alphaNum && !(c == '-' && i > 0 && i < len(s)-1) {
			return false
		}
	}
	return true
}

func validFixtureRoot(s string) bool {
	const prefix = "/tmp/vward-lab-test-"
	if len(s) > 48 || !strings.HasPrefix(s, prefix) {
		return false
	}
	// Check the allowed bytes before invoking lexical normalization.
	return validID(s[len(prefix):]) && path.Clean(s) == s
}

func validFixturePort(n uint16) bool {
	return n >= 1024 && n != 17801 && !(n >= 15353 && n <= 15360)
}

// Build constructs the deterministic synthetic resource description. A bad or
// ambiguous input yields a zero plan and HOLD, without echoing raw input.
func Build(req Request) (Plan, error) {
	if !validFixtureRoot(req.FixtureRoot) {
		return Plan{}, fmt.Errorf("%w: invalid fixture root", ErrHold)
	}
	if !validID(req.RunID) {
		return Plan{}, fmt.Errorf("%w: invalid run ID", ErrHold)
	}
	vpn := req.Mode == All || req.Mode == VPN
	ads := req.Mode == All || req.Mode == ADS
	if !vpn && !ads {
		return Plan{}, fmt.Errorf("%w: invalid component mode", ErrHold)
	}
	if vpn && !validFixturePort(req.ProbePort) || !vpn && req.ProbePort != 0 {
		return Plan{}, fmt.Errorf("%w: invalid VPN fixture port", ErrHold)
	}
	for i, n := range req.ADSPorts {
		if !ads {
			if n != 0 {
				return Plan{}, fmt.Errorf("%w: unexpected ADS fixture port", ErrHold)
			}
			continue
		}
		if !validFixturePort(n) || vpn && n == req.ProbePort {
			return Plan{}, fmt.Errorf("%w: invalid or conflicting ADS fixture port", ErrHold)
		}
		for j := 0; j < i; j++ {
			if n == req.ADSPorts[j] {
				return Plan{}, fmt.Errorf("%w: duplicate ADS fixture port", ErrHold)
			}
		}
	}

	root := req.FixtureRoot + "/" + req.RunID
	label := "vward-lab-" + req.RunID
	rs := make([]Resource, 0, 24)
	rs = append(rs,
		Resource{Kind: Path, Name: "root", Value: root},
		Resource{Kind: Path, Name: "config", Value: root + "/config"},
		Resource{Kind: Path, Name: "runtime", Value: root + "/runtime"},
		Resource{Kind: Path, Name: "logs", Value: root + "/logs"},
		Resource{Kind: Label, Name: "package", Value: label},
	)
	if vpn {
		rs = append(rs,
			Resource{Kind: Path, Name: "vpn-runtime", Value: root + "/runtime/vpn"},
			Resource{Kind: Path, Name: "vpn-socket", Value: root + "/runtime/vpn/control.sock"},
			Resource{Kind: Path, Name: "vpn-pid", Value: root + "/runtime/vpn/pid"},
			Resource{Kind: Path, Name: "vpn-log", Value: root + "/logs/vpn.log"},
			Resource{Kind: Label, Name: "vpn-process", Value: label + "-vpn"},
			Resource{Kind: Port, Name: "vpn-probe", Number: req.ProbePort},
		)
	}
	if ads {
		rs = append(rs,
			Resource{Kind: Path, Name: "ads-config", Value: root + "/config/ads"},
			Resource{Kind: Path, Name: "ads-runtime", Value: root + "/runtime/ads"},
			Resource{Kind: Path, Name: "ads-pid", Value: root + "/runtime/ads/pid"},
			Resource{Kind: Path, Name: "ads-log", Value: root + "/logs/ads.log"},
			Resource{Kind: Label, Name: "ads-process", Value: label + "-ads"},
		)
		for i, profile := range [4]string{"base", "tv", "mobile", "iot"} {
			rs = append(rs,
				Resource{Kind: Label, Name: "ads-profile-" + profile, Value: label + "-ads-" + profile},
				Resource{Kind: Port, Name: "ads-port-" + profile, Number: req.ADSPorts[i]},
			)
		}
	}
	return Plan{request: req, resources: rs}, nil
}
