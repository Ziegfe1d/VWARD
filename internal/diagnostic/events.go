package diagnostic

import "encoding/json"

// EventCode names supplied synthetic observations, not actual router events.
type EventCode uint8

const (
	EventVPNStarted EventCode = iota + 1
	EventVPNStopped
	EventBackendHealthPass
	EventBackendHealthFail
	EventADSStarted
	EventADSStopped
	EventPendingDetected
	EventConfigSaved
	EventNativeConflict
	EventUnknown
)

const (
	maxEventRecords = 256
	maxEventWindow  = 86400
	maxEventJSON    = 4 * 1024
)

// Event.At is a synthetic logical second, not a wall clock timestamp.
type Event struct {
	Code EventCode
	At   uint64
}

// EventSnapshot describes a supplied synthetic observation window. Complete
// means all supplied records for that window are represented, not that any
// actual log was read or that each record is a unique occurrence.
type EventSnapshot struct {
	Complete      bool
	AsOf          uint64
	WindowSeconds uint32
	Events        []Event
}

// EventSummary owns only fixed-size counts; it retains no input slice or time.
type EventSummary struct {
	valid    bool
	complete bool
	counts   [EventUnknown]uint16
}

// The wire struct exposes only fixed labels, in a fixed order. A null count
// object means an incomplete observation window, not zero observed records.
type eventSummaryWire struct {
	Schema uint8            `json:"schema"`
	Scope  string           `json:"scope"`
	State  string           `json:"state"`
	Counts *eventCountsWire `json:"counts"`
}

type eventCountsWire struct {
	VPNStarted        uint16 `json:"vpn-started"`
	VPNStopped        uint16 `json:"vpn-stopped"`
	BackendHealthPass uint16 `json:"backend-health-pass"`
	BackendHealthFail uint16 `json:"backend-health-fail"`
	ADSStarted        uint16 `json:"ads-started"`
	ADSStopped        uint16 `json:"ads-stopped"`
	PendingDetected   uint16 `json:"pending-detected"`
	ConfigSaved       uint16 `json:"config-saved"`
	NativeConflict    uint16 `json:"native-conflict"`
	UnknownEvent      uint16 `json:"unknown-event"`
}

// SummarizeEvents validates every supplied record, even when incomplete.
// A record at the window boundary is included; checking the future bound
// before subtracting prevents unsigned underflow. Repeated records count
// separately, and no claim about unique actual events is made.
func SummarizeEvents(s EventSnapshot) (EventSummary, error) {
	if s.AsOf == 0 || s.WindowSeconds == 0 || s.WindowSeconds > maxEventWindow || len(s.Events) > maxEventRecords {
		return EventSummary{}, ErrHold
	}
	out := EventSummary{valid: true, complete: s.Complete}
	for _, event := range s.Events {
		if event.Code < EventVPNStarted || event.Code > EventUnknown || event.At == 0 || event.At > s.AsOf || s.AsOf-event.At > uint64(s.WindowSeconds) {
			return EventSummary{}, ErrHold
		}
		if s.Complete {
			out.counts[event.Code-1]++
		}
	}
	return out, nil
}

// JSON returns an independent encoding. No timestamps, record payloads or
// partial counts reach the fixed wire schema.
func (s EventSummary) JSON() ([]byte, error) {
	if !s.valid {
		return nil, ErrHold
	}
	w := eventSummaryWire{Schema: 1, Scope: "synthetic", State: "unknown"}
	if s.complete {
		w.State = "known"
		w.Counts = &eventCountsWire{
			VPNStarted:        s.counts[EventVPNStarted-1],
			VPNStopped:        s.counts[EventVPNStopped-1],
			BackendHealthPass: s.counts[EventBackendHealthPass-1],
			BackendHealthFail: s.counts[EventBackendHealthFail-1],
			ADSStarted:        s.counts[EventADSStarted-1],
			ADSStopped:        s.counts[EventADSStopped-1],
			PendingDetected:   s.counts[EventPendingDetected-1],
			ConfigSaved:       s.counts[EventConfigSaved-1],
			NativeConflict:    s.counts[EventNativeConflict-1],
			UnknownEvent:      s.counts[EventUnknown-1],
		}
	}
	b, err := json.Marshal(w)
	if err != nil || len(b) > maxEventJSON {
		return nil, ErrHold
	}
	return b, nil
}
