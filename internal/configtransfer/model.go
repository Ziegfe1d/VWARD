// Package configtransfer handles bounded, synthetic configuration intent
// fixtures. It does not read, save, apply or otherwise use router configuration.
package configtransfer

import "errors"

// ErrHold is the only public error. It contains no supplied data.
var ErrHold = errors.New("config transfer HOLD: invalid or unsupported fixture")

type intent uint8

const (
	intentAll intent = iota + 1
	intentVPN
	intentADS
)

func (i intent) label() string {
	switch i {
	case intentAll:
		return "all"
	case intentVPN:
		return "vpn"
	case intentADS:
		return "ads"
	default:
		return ""
	}
}

type failover struct {
	autoServer         bool
	autoCountry        bool
	maxHealthLatencyMS uint16
}

func (f failover) valid() bool {
	return (!f.autoCountry || f.autoServer) &&
		(f.maxHealthLatencyMS == 0 || f.maxHealthLatencyMS >= 100 && f.maxHealthLatencyMS <= 5000)
}

// Transfer holds only the explicitly selected sections. The absent component
// intent is not a default and does not describe the actual installed state.
// Values are immutable outside the package and contain no reference fields.
type Transfer struct {
	hasComponents bool
	component     intent
	hasFailover   bool
	failover      failover
}

func (t Transfer) valid() bool {
	if !t.hasComponents && !t.hasFailover {
		return false
	}
	if t.hasComponents {
		if t.component.label() == "" {
			return false
		}
	} else if t.component != 0 {
		return false
	}
	if t.hasFailover {
		if !t.failover.valid() {
			return false
		}
	} else if t.failover != (failover{}) {
		return false
	}
	return true
}

// PreviewResult is a comparison of selected synthetic sections, not an
// operation or an authorization to change anything.
type PreviewResult struct {
	before Transfer
	after  Transfer
}

// Preview validates the candidate and compares only selected sections. Current
// must supply each selected section; no default is invented for any missing
// value. No changes are made even when the preview succeeds.
func Preview(current, candidate Transfer) (PreviewResult, error) {
	if !current.valid() || !candidate.valid() ||
		candidate.hasComponents && !current.hasComponents ||
		candidate.hasFailover && !current.hasFailover {
		return PreviewResult{}, ErrHold
	}
	effective := current.component
	if candidate.hasComponents {
		effective = candidate.component
	}
	if effective == intentADS && candidate.hasFailover && current.failover != candidate.failover {
		return PreviewResult{}, ErrHold
	}
	// A partial preview retains only values selected by the candidate.
	var before Transfer
	if candidate.hasComponents {
		before.hasComponents = true
		before.component = current.component
	}
	if candidate.hasFailover {
		before.hasFailover = true
		before.failover = current.failover
	}
	return PreviewResult{before: before, after: candidate}, nil
}
