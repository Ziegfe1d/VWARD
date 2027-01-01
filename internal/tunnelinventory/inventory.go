// Package tunnelinventory models sanitized synthetic interface records only.
// It does not discover, connect to, or modify any real interface.
package tunnelinventory

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

type Role string

const (
	RoleProvider    Role = "provider"
	RoleLAN         Role = "lan"
	RoleOwnVPN      Role = "own-vpn"
	RoleExistingVPN Role = "existing-vpn"
	RoleOther       Role = "other"
	RoleUnknown     Role = "unknown"
)

type LinkState string

const (
	StateUp      LinkState = "up"
	StateDown    LinkState = "down"
	StateUnknown LinkState = "unknown"
)

type Capability string

const (
	CapabilityYes     Capability = "yes"
	CapabilityNo      Capability = "no"
	CapabilityUnknown Capability = "unknown"
	CapabilityNA      Capability = "na"
)

type Family string

const (
	FamilyWireGuard Family = "wireguard"
	FamilyAmneziaWG Family = "amneziawg"
	FamilyOpenVPN   Family = "openvpn"
	FamilySSTP      Family = "sstp"
	FamilyPPTP      Family = "pptp"
	FamilyL2TP      Family = "l2tp"
	FamilyIPsec     Family = "ipsec"
	FamilyProxy     Family = "proxy"
	FamilyOpkg      Family = "opkg"
	FamilyOther     Family = "other"
	FamilyUnknown   Family = "unknown"
)

type Record struct {
	ID, NativeType string
	Role           Role
	State, Link    LinkState
	NativeRoute    Capability
}

type Snapshot struct {
	Complete   bool
	Interfaces []Record
}

type Entry struct {
	ID                          string
	Family                      Family
	Role                        Role
	State, Link                 LinkState
	Candidate, Ready, Uncertain bool
}

// Inventory contains only model classifications. Its stored entries are private.
type Inventory struct {
	complete bool
	entries  []Entry
	valid    bool
}

var ErrHold = errors.New("HOLD: tunnel inventory not confirmed")

func asciiLetter(b byte) bool {
	return b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z'
}

func asciiToken(s string, max int, allowSlash bool) bool {
	if len(s) == 0 || len(s) > max || !asciiLetter(s[0]) {
		return false
	}
	for i := 1; i < len(s); i++ {
		b := s[i]
		switch {
		case asciiLetter(b), b >= '0' && b <= '9', b == '_', b == '-':
		case allowSlash && b == '/' && i < len(s)-1 && s[i-1] != '/':
		default:
			return false
		}
	}
	return true
}

func validID(s string) bool {
	return asciiToken(s, 64, true)
}

func validRecord(r Record) bool {
	if !validID(r.ID) || !asciiToken(r.NativeType, 32, false) {
		return false
	}
	validState := func(s LinkState) bool {
		return s == StateUp || s == StateDown || s == StateUnknown
	}
	if !validState(r.State) || !validState(r.Link) {
		return false
	}
	switch r.Role {
	case RoleProvider, RoleLAN, RoleOwnVPN, RoleOther:
		return r.NativeRoute == CapabilityNA
	case RoleUnknown:
		return r.NativeRoute == CapabilityUnknown
	case RoleExistingVPN:
		return r.NativeRoute == CapabilityYes || r.NativeRoute == CapabilityNo || r.NativeRoute == CapabilityUnknown
	default:
		return false
	}
}

func familyOf(typ string) Family {
	switch strings.ToLower(typ) {
	case "wireguard":
		return FamilyWireGuard
	case "amneziawg":
		return FamilyAmneziaWG
	case "openvpn":
		return FamilyOpenVPN
	case "sstp":
		return FamilySSTP
	case "pptp":
		return FamilyPPTP
	case "l2tp":
		return FamilyL2TP
	case "ipsec", "ike", "xfrm":
		return FamilyIPsec
	case "proxy":
		return FamilyProxy
	case "opkgtun", "opkgtap":
		return FamilyOpkg
	case "unknown":
		return FamilyUnknown
	default:
		return FamilyOther
	}
}

func classify(r Record) Entry {
	e := Entry{ID: r.ID, Family: familyOf(r.NativeType), Role: r.Role, State: r.State, Link: r.Link}
	switch r.Role {
	case RoleUnknown:
		e.Uncertain = true
	case RoleExistingVPN:
		if e.Family == FamilyUnknown || e.Family == FamilyOther || r.NativeRoute == CapabilityUnknown {
			e.Uncertain = true
		} else if r.NativeRoute == CapabilityYes {
			e.Candidate = true
			e.Uncertain = r.State == StateUnknown || r.Link == StateUnknown
			e.Ready = r.State == StateUp && r.Link == StateUp
		}
	}
	return e
}

// Build classifies an explicit synthetic snapshot. Completeness is supplied by
// the fixture, not established by this model. Invalid input returns no entries.
func Build(s Snapshot) (Inventory, error) {
	if len(s.Interfaces) > 128 {
		return Inventory{}, fmt.Errorf("%w: snapshot-limit", ErrHold)
	}
	entries := make([]Entry, 0, len(s.Interfaces))
	seen := make(map[string]struct{}, len(s.Interfaces))
	for _, r := range s.Interfaces {
		if !validRecord(r) {
			return Inventory{}, fmt.Errorf("%w: invalid-record", ErrHold)
		}
		key := strings.ToLower(r.ID)
		if _, exists := seen[key]; exists {
			return Inventory{}, fmt.Errorf("%w: duplicate-id", ErrHold)
		}
		seen[key] = struct{}{}
		entries = append(entries, classify(r))
	}
	sort.Slice(entries, func(a, b int) bool {
		return strings.ToLower(entries[a].ID) < strings.ToLower(entries[b].ID)
	})
	return Inventory{complete: s.Complete, entries: entries, valid: true}, nil
}

// Entries returns a defensive copy of the immutable model's ordered entries.
func (i Inventory) Entries() []Entry {
	return append([]Entry(nil), i.entries...)
}
