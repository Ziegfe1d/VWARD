package filtermeter

import (
	"errors"
	"net/netip"
	"time"
)

// A Lease records an opaque, stable, nonzero inventory ID, never a DNS request
// ID, IP-as-identity, MAC-derived ID or guessed vendor. A fresh complete snapshot
// replaces the old one; rows do not accumulate. This is a stand-only adapter.
type Lease struct {
	ID      ID
	Address netip.Addr
	Until   time.Time
}
type Inventory struct {
	leases     map[netip.Addr]Lease
	validUntil time.Time
}

func NewInventory(rows []Lease, validUntil time.Time) (*Inventory, error) {
	if len(rows) > 2048 || validUntil.IsZero() {
		return nil, errors.New("invalid or unbounded inventory")
	}
	s := &Inventory{map[netip.Addr]Lease{}, validUntil}
	for _, r := range rows {
		a := r.Address.Unmap()
		if r.ID == 0 || r.Until.IsZero() || a.Zone() != "" || !a.IsGlobalUnicast() || a.IsLinkLocalUnicast() {
			return nil, errors.New("unverified client row")
		}
		r.Address = a
		old, ok := s.leases[a]
		if ok {
			if old.ID != r.ID {
				r.ID = 0
			}
			if old.Until.Before(r.Until) {
				r.Until = old.Until
			}
		}
		s.leases[a] = r
	}
	return s, nil
}

// Never called by the stock forwarding listener. A future adapter must prove a
// directly observed client transport, not an asserted EDNS field or proxy peer.
func (s *Inventory) lookup(peer netip.Addr, at time.Time, direct bool) ID {
	if s == nil || !direct || at.IsZero() || !at.Before(s.validUntil) {
		return 0
	}
	r, ok := s.leases[peer.Unmap()]
	if !ok || !at.Before(r.Until) {
		return 0
	}
	return r.ID
}
