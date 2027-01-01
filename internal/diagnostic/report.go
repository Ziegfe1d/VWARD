// Package diagnostic provides a pure, bounded report of supplied synthetic observations.
// It does not collect observations, access the router, or verify client traffic.
package diagnostic

import (
	"encoding/json"
	"errors"
)

// ErrHold deliberately carries no input values.
var ErrHold = errors.New("diagnostic HOLD: inconsistent input")

type State uint8

const (
	Unknown State = iota
	Positive
	Negative
	Disabled
)

type Reason uint8

const (
	NotObserved Reason = iota
	Unavailable
	Timeout
	Observed
	Stale
	NotInstalled
	DisabledReason
)

type Mode uint8

const (
	ModeUnknown Mode = iota
	ModeAll
	ModeVPN
	ModeADS
)

type Model uint8

const (
	ModelUnknown Model = iota
	VivaKN1913
	Other
)

type Arch uint8

const (
	ArchUnknown Arch = iota
	MIPSLE
	MIPS
	ARM64
)

type Version struct {
	Known               bool
	Major, Minor, Patch uint16
}

// Observation.At is a synthetic logical second, not a wall clock timestamp.
type Observation struct {
	Value  State
	At     uint64
	Reason Reason
}

type Metric struct {
	Known bool
	At    uint64
	Count uint32
}

type Memory struct {
	Known                               bool
	At                                  uint64
	TotalKiB, AvailableKiB, SwapTotalKiB uint32
}

// Snapshot contains observations only. Backend status is not a client path test;
// this IPv4 check covers conflicts in checked settings, not measured routing.
// Pending observations do not establish completed changes. Owned routes exclude
// foreign routes; a known count of zero does not establish their absence.
type Snapshot struct {
	AsOf                              uint64
	Version                           Version
	Mode                              Mode
	Model                             Model
	Arch                              Arch
	Memory                            Memory
	VPNBackend, TunnelIPv4ConflictFree Observation
	ADSBackend, ADSPending             Observation
	DomainPending, IPPending           Observation
	ADSProfiles, ADSAssignments        Metric
	DomainGroupCount, IPOwnedCount      Metric
}

// Report owns a fixed-size wire value, with no mutable references to inputs.
type Report struct {
	valid bool
	wire  reportWire
}

// Keep these field orders stable. No untyped input text reaches this schema.
type reportWire struct {
	Schema                 uint8           `json:"schema"`
	Scope                  string          `json:"scope"`
	Version                versionWire     `json:"version"`
	Mode                   string          `json:"mode"`
	Model                  string          `json:"model"`
	Arch                   string          `json:"arch"`
	Memory                 memoryWire      `json:"memory"`
	VPNBackend             observationWire `json:"vpn_backend"`
	TunnelIPv4ConflictFree observationWire `json:"tunnel_ipv4_conflict_free"`
	ADSBackend             observationWire `json:"ads_backend"`
	ADSPending             observationWire `json:"ads_pending"`
	DomainPending          observationWire `json:"domain_pending"`
	IPPending              observationWire `json:"ip_pending"`
	ADSProfiles            metricWire      `json:"ads_profiles"`
	ADSAssignments         metricWire      `json:"ads_assignments"`
	DomainGroupCount       metricWire      `json:"domain_group_count"`
	IPOwnedCount           metricWire      `json:"ip_owned_count"`
}

type versionWire struct {
	State string `json:"state"`
	Major uint16 `json:"major"`
	Minor uint16 `json:"minor"`
	Patch uint16 `json:"patch"`
}

type observationWire struct {
	State  string `json:"state"`
	Reason string `json:"reason"`
	Age    string `json:"age"`
}

type metricWire struct {
	State  string `json:"state"`
	Count  uint32 `json:"count"`
	Reason string `json:"reason"`
	Age    string `json:"age"`
}

type memoryWire struct {
	State        string `json:"state"`
	TotalKiB     uint32 `json:"total_kib"`
	AvailableKiB uint32 `json:"available_kib"`
	SwapTotalKiB uint32 `json:"swap_total_kib"`
	Reason       string `json:"reason"`
	Age          string `json:"age"`
}

const (
	freshSeconds uint64 = 300
	maxMemoryKiB uint32 = 16 * 1024 * 1024
	maxCount     uint32 = 1000000
	maxReport           = 8 * 1024
)

func ageClass(asOf, at uint64) (string, bool) {
	switch {
	case at == 0:
		return "unknown", true
	case at > asOf:
		return "", false
	case asOf-at > freshSeconds:
		return "stale", true
	default:
		return "fresh", true
	}
}

func unknownObservation() observationWire {
	return observationWire{"unknown", "not_observed", "unknown"}
}

func buildObservation(asOf uint64, o Observation, absent, modeUnknown bool) (observationWire, bool) {
	age, ok := ageClass(asOf, o.At)
	if !ok {
		return observationWire{}, false
	}
	var out observationWire
	switch o.Value {
	case Unknown:
		switch o.Reason {
		case NotObserved:
			if o.At != 0 {
				return observationWire{}, false
			}
			out = unknownObservation()
		case Unavailable:
			out = observationWire{"unknown", "unavailable", age}
		case Timeout:
			out = observationWire{"unknown", "timeout", age}
		case Stale:
			if age != "stale" {
				return observationWire{}, false
			}
			out = observationWire{"unknown", "stale", age}
		default:
			return observationWire{}, false
		}
	case Positive, Negative:
		if o.Reason != Observed || o.At == 0 || absent {
			return observationWire{}, false
		}
		state := "positive"
		if o.Value == Negative {
			state = "negative"
		}
		out = observationWire{state, "observed", age}
	case Disabled:
		if o.Reason != DisabledReason || o.At == 0 || absent {
			return observationWire{}, false
		}
		out = observationWire{"disabled", "disabled", age}
	default:
		return observationWire{}, false
	}
	if absent {
		return observationWire{"not_installed", "not_installed", "unknown"}, true
	}
	if modeUnknown {
		return unknownObservation(), true
	}
	if age == "stale" {
		return observationWire{"unknown", "stale", "stale"}, true
	}
	return out, true
}

func buildMetric(asOf uint64, m Metric, cap uint32, absent, modeUnknown bool) (metricWire, bool) {
	age, ok := ageClass(asOf, m.At)
	if !ok || m.Count > cap {
		return metricWire{}, false
	}
	if m.Known {
		if m.At == 0 || absent {
			return metricWire{}, false
		}
	} else if m.Count != 0 || m.At != 0 {
		return metricWire{}, false
	}
	switch {
	case absent:
		return metricWire{"not_installed", 0, "not_installed", "unknown"}, true
	case modeUnknown || !m.Known:
		return metricWire{"unknown", 0, "not_observed", "unknown"}, true
	case age == "stale":
		return metricWire{"unknown", 0, "stale", "stale"}, true
	default:
		return metricWire{"known", m.Count, "observed", age}, true
	}
}

func buildMemory(asOf uint64, m Memory) (memoryWire, bool) {
	age, ok := ageClass(asOf, m.At)
	if !ok || m.TotalKiB > maxMemoryKiB || m.AvailableKiB > m.TotalKiB || m.SwapTotalKiB > maxMemoryKiB {
		return memoryWire{}, false
	}
	if !m.Known {
		if m.At != 0 || m.TotalKiB != 0 || m.AvailableKiB != 0 || m.SwapTotalKiB != 0 {
			return memoryWire{}, false
		}
		return memoryWire{"unknown", 0, 0, 0, "not_observed", "unknown"}, true
	}
	if m.At == 0 {
		return memoryWire{}, false
	}
	if age == "stale" {
		return memoryWire{"unknown", 0, 0, 0, "stale", "stale"}, true
	}
	return memoryWire{"known", m.TotalKiB, m.AvailableKiB, m.SwapTotalKiB, "observed", age}, true
}

// Build validates every supplied field before exposing a report. Even masked
// observations in unknown mode must be internally consistent.
func Build(s Snapshot) (Report, error) {
	if s.AsOf == 0 || s.Mode > ModeADS || s.Model > Other || s.Arch > ARM64 {
		return Report{}, ErrHold
	}
	w := reportWire{
		Schema: 1,
		Scope:  "synthetic",
		Mode:   [...]string{"unknown", "all", "vpn", "ads"}[s.Mode],
		Model:  [...]string{"unknown", "viva_kn1913", "other"}[s.Model],
		Arch:   [...]string{"unknown", "mipsle", "mips", "arm64"}[s.Arch],
	}
	v := s.Version
	if v.Major > 999 || v.Minor > 999 || v.Patch > 999 {
		return Report{}, ErrHold
	}
	if v.Known {
		w.Version = versionWire{"known", v.Major, v.Minor, v.Patch}
	} else {
		if v.Major != 0 || v.Minor != 0 || v.Patch != 0 {
			return Report{}, ErrHold
		}
		w.Version = versionWire{"unknown", 0, 0, 0}
	}
	var ok bool
	w.Memory, ok = buildMemory(s.AsOf, s.Memory)
	if !ok {
		return Report{}, ErrHold
	}

	vpnAbsent := s.Mode == ModeADS
	adsAbsent := s.Mode == ModeVPN
	modeUnknown := s.Mode == ModeUnknown
	for _, item := range [...]struct {
		dst    *observationWire
		src    Observation
		absent bool
	}{
		{&w.VPNBackend, s.VPNBackend, vpnAbsent},
		{&w.TunnelIPv4ConflictFree, s.TunnelIPv4ConflictFree, vpnAbsent},
		{&w.ADSBackend, s.ADSBackend, adsAbsent},
		{&w.ADSPending, s.ADSPending, adsAbsent},
		{&w.DomainPending, s.DomainPending, vpnAbsent},
		{&w.IPPending, s.IPPending, vpnAbsent},
	} {
		*item.dst, ok = buildObservation(s.AsOf, item.src, item.absent, modeUnknown)
		if !ok {
			return Report{}, ErrHold
		}
	}
	for _, item := range [...]struct {
		dst    *metricWire
		src    Metric
		cap    uint32
		absent bool
	}{
		{&w.ADSProfiles, s.ADSProfiles, 8, adsAbsent},
		{&w.ADSAssignments, s.ADSAssignments, maxCount, adsAbsent},
		{&w.DomainGroupCount, s.DomainGroupCount, maxCount, vpnAbsent},
		{&w.IPOwnedCount, s.IPOwnedCount, maxCount, vpnAbsent},
	} {
		*item.dst, ok = buildMetric(s.AsOf, item.src, item.cap, item.absent, modeUnknown)
		if !ok {
			return Report{}, ErrHold
		}
	}
	return Report{valid: true, wire: w}, nil
}

// JSON returns a new independent encoding; logical timestamps never leave
// Build. An invalid zero Report cannot produce a plausible-looking report.
func (r Report) JSON() ([]byte, error) {
	if !r.valid {
		return nil, ErrHold
	}
	b, err := json.Marshal(r.wire)
	if err != nil || len(b) > maxReport {
		return nil, ErrHold
	}
	return b, nil
}
