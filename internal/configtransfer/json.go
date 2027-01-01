package configtransfer

import (
	"bytes"
	"encoding/json"
	"io"
	"strconv"
)

const maxDocumentBytes = 4 * 1024

// Decode accepts only an explicit schema-1 synthetic fixture. Token-by-token
// decoding detects duplicates and unrecognized fields before constructing the
// typed result. Decoder errors and raw input are never returned or retained.
func Decode(data []byte) (Transfer, error) {
	if len(data) == 0 || len(data) > maxDocumentBytes {
		return Transfer{}, ErrHold
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if !delimiter(d, '{') {
		return Transfer{}, ErrHold
	}
	var t Transfer
	var hasSchema bool
	for d.More() {
		k, ok := key(d)
		if !ok {
			return Transfer{}, ErrHold
		}
		switch k {
		case "schema":
			if hasSchema {
				return Transfer{}, ErrHold
			}
			n, ok := unsigned(d)
			if !ok || n != 1 {
				return Transfer{}, ErrHold
			}
			hasSchema = true
		case "components":
			if t.hasComponents {
				return Transfer{}, ErrHold
			}
			t.component, ok = decodeComponents(d)
			if !ok {
				return Transfer{}, ErrHold
			}
			t.hasComponents = true
		case "failover":
			if t.hasFailover {
				return Transfer{}, ErrHold
			}
			t.failover, ok = decodeFailover(d)
			if !ok {
				return Transfer{}, ErrHold
			}
			t.hasFailover = true
		default:
			return Transfer{}, ErrHold
		}
	}
	if !delimiter(d, '}') || !hasSchema || !t.valid() {
		return Transfer{}, ErrHold
	}
	// Whitespace is permitted but a second token or malformed trailing text is
	// not. The decoder operates on an already size-bounded memory slice.
	if _, err := d.Token(); err != io.EOF {
		return Transfer{}, ErrHold
	}
	return t, nil
}

func delimiter(d *json.Decoder, want json.Delim) bool {
	v, err := d.Token()
	return err == nil && v == want
}

func key(d *json.Decoder) (string, bool) {
	v, err := d.Token()
	s, ok := v.(string)
	return s, err == nil && ok
}

func boolean(d *json.Decoder) (bool, bool) {
	v, err := d.Token()
	b, ok := v.(bool)
	return b, err == nil && ok
}

func unsigned(d *json.Decoder) (uint16, bool) {
	v, err := d.Token()
	n, ok := v.(json.Number)
	if err != nil || !ok {
		return 0, false
	}
	// Reject signs, decimals and exponents rather than silently coercing.
	u, err := strconv.ParseUint(n.String(), 10, 16)
	return uint16(u), err == nil
}

func decodeComponents(d *json.Decoder) (intent, bool) {
	if !delimiter(d, '{') {
		return 0, false
	}
	var i intent
	for d.More() {
		k, ok := key(d)
		if !ok || k != "intent" || i != 0 {
			return 0, false
		}
		s, ok := key(d)
		if !ok {
			return 0, false
		}
		switch s {
		case "all":
			i = intentAll
		case "vpn":
			i = intentVPN
		case "ads":
			i = intentADS
		default:
			return 0, false
		}
	}
	return i, delimiter(d, '}') && i != 0
}

func decodeFailover(d *json.Decoder) (failover, bool) {
	if !delimiter(d, '{') {
		return failover{}, false
	}
	const (
		serverBit uint8 = 1 << iota
		countryBit
		latencyBit
	)
	var f failover
	var seen uint8
	for d.More() {
		k, ok := key(d)
		if !ok {
			return failover{}, false
		}
		switch k {
		case "auto_server":
			if seen&serverBit != 0 {
				return failover{}, false
			}
			f.autoServer, ok = boolean(d)
			seen |= serverBit
		case "auto_country":
			if seen&countryBit != 0 {
				return failover{}, false
			}
			f.autoCountry, ok = boolean(d)
			seen |= countryBit
		case "max_health_latency_ms":
			if seen&latencyBit != 0 {
				return failover{}, false
			}
			f.maxHealthLatencyMS, ok = unsigned(d)
			seen |= latencyBit
		default:
			return failover{}, false
		}
		if !ok {
			return failover{}, false
		}
	}
	return f, delimiter(d, '}') && seen == serverBit|countryBit|latencyBit && f.valid()
}

// Wire values are short-lived render values only. Keys, labels and scope are
// fixed; strings can only be produced by the finite intent enum.
type transferWire struct {
	Schema     uint8           `json:"schema"`
	Components *componentsWire `json:"components,omitempty"`
	Failover   *failoverWire   `json:"failover,omitempty"`
}

type componentsWire struct {
	Intent string `json:"intent"`
}

type failoverWire struct {
	AutoServer         bool   `json:"auto_server"`
	AutoCountry        bool   `json:"auto_country"`
	MaxHealthLatencyMS uint16 `json:"max_health_latency_ms"`
}

func (t Transfer) JSON() ([]byte, error) {
	if !t.valid() {
		return nil, ErrHold
	}
	w := transferWire{Schema: 1}
	if t.hasComponents {
		w.Components = &componentsWire{Intent: t.component.label()}
	}
	if t.hasFailover {
		w.Failover = &failoverWire{
			AutoServer: t.failover.autoServer,
			AutoCountry: t.failover.autoCountry,
			MaxHealthLatencyMS: t.failover.maxHealthLatencyMS,
		}
	}
	return boundedJSON(w)
}

type changeWire[T comparable] struct {
	Before  T    `json:"before"`
	After   T    `json:"after"`
	Changed bool `json:"changed"`
}

func change[T comparable](before, after T) changeWire[T] {
	return changeWire[T]{Before: before, After: after, Changed: before != after}
}

type componentPreviewWire struct {
	Intent changeWire[string] `json:"intent"`
}

type failoverPreviewWire struct {
	AutoServer         changeWire[bool]   `json:"auto_server"`
	AutoCountry        changeWire[bool]   `json:"auto_country"`
	MaxHealthLatencyMS changeWire[uint16] `json:"max_health_latency_ms"`
}

type previewWire struct {
	Schema     uint8                 `json:"schema"`
	Scope      string                `json:"scope"`
	Components *componentPreviewWire `json:"components,omitempty"`
	Failover   *failoverPreviewWire  `json:"failover,omitempty"`
}

func (p PreviewResult) JSON() ([]byte, error) {
	if !p.before.valid() || !p.after.valid() ||
		p.before.hasComponents != p.after.hasComponents ||
		p.before.hasFailover != p.after.hasFailover {
		return nil, ErrHold
	}
	w := previewWire{Schema: 1, Scope: "synthetic_preview_only"}
	if p.after.hasComponents {
		w.Components = &componentPreviewWire{
			Intent: change(p.before.component.label(), p.after.component.label()),
		}
	}
	if p.after.hasFailover {
		w.Failover = &failoverPreviewWire{
			AutoServer: change(p.before.failover.autoServer, p.after.failover.autoServer),
			AutoCountry: change(p.before.failover.autoCountry, p.after.failover.autoCountry),
			MaxHealthLatencyMS: change(p.before.failover.maxHealthLatencyMS, p.after.failover.maxHealthLatencyMS),
		}
	}
	return boundedJSON(w)
}

// boundedJSON is private; only the two fixed wire types call it.
func boundedJSON[T transferWire | previewWire](v T) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil || len(b) > maxDocumentBytes {
		return nil, ErrHold
	}
	return b, nil
}
