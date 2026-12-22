package adaptive

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// RUWANRoute describes the policy from a verified routing snapshot.
// Zero is deliberately unknown, never permission to replace a route.
type RUWANRoute uint8

const (
	RUWANUnknown RUWANRoute = iota
	RUWANAutomatic
	RUWANManualVPN
	RUWANManual
)

// RUWANDecision is a proposal, not a confirmed route or permission to write.
type RUWANDecision uint8

const (
	RUWANUnchanged RUWANDecision = iota
	RUWANViaProvider
	RUWANPreserve
	RUWANDeferred
)

type RUWANPolicy struct {
	Enabled bool
	// OtherZones contains explicitly configured DNS suffixes, not addresses.
	OtherZones []string
}

// Decide is side-effect-free. The caller must establish route ownership and
// resolve service-wide dependencies before applying any proposed WAN route.
func (p RUWANPolicy) Decide(raw string, current RUWANRoute) RUWANDecision {
	if !p.Enabled || !p.matches(raw) {
		return RUWANUnchanged
	}
	switch current {
	case RUWANAutomatic:
		return RUWANViaProvider
	case RUWANManualVPN, RUWANManual:
		return RUWANPreserve
	default:
		return RUWANDeferred
	}
}

func (p RUWANPolicy) matches(raw string) bool {
	raw = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), ".")
	if strings.HasSuffix(raw, ".") {
		return false
	}
	// The wire spelling is Punycode. For this read-only classification of
	// a display name, recognize the Cyrillic .рф zone without producing a
	// DNS label for the writer; an actual write needs a normalized wire name.
	if strings.HasSuffix(raw, ".рф") || strings.HasSuffix(raw, ".xn--p1ai") {
		body := raw[:strings.LastIndexByte(raw, '.')]
		if utf8.ValidString(body) {
			body = strings.Map(func(r rune) rune {
				if r <= unicode.MaxASCII {
					return r
				}
				if unicode.IsLetter(r) && unicode.In(r, unicode.Cyrillic) {
					return 'a'
				}
				return '_'
			}, body)
			return normalizeName(body+".xn--p1ai") != ""
		}
		return false
	}
	name := normalizeName(raw)
	if name == "" || routerOwn(name) || SharedCDN(name) != "" {
		return false
	}
	// Reuse the known Russian domains, but don't add .su to this option
	// merely because the legacy Autopick exclusion also covers that zone.
	if ruZone(name) && !strings.HasSuffix(name, ".su") {
		return true
	}
	for _, entry := range p.OtherZones {
		domain := normalizeName(entry)
		if domain != "" && SharedCDN(domain) == "" && !routerOwn(domain) &&
			(name == domain || strings.HasSuffix(name, "."+domain)) {
			return true
		}
	}
	return false
}
