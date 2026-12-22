// Package filtermeter counts eligible DNS requests and actual filter decisions,
// not blocked packets or distinct advertisements. Counters live in RAM only.
package filtermeter

import "sync"

// ID zero means unattributed. Non-zero IDs must be supplied by an independently
// verified client identity layer. A request ID, forwarded peer or hostname is not an ID.
type ID uint32
type Counts struct{ Total, Blocked uint64 }
type Snapshot struct {
	Total, Unattributed Counts
	Devices             map[ID]Counts
}
type Meter struct {
	mu    sync.Mutex
	limit int
	s     Snapshot
}

func New(limit int) *Meter {
	if limit < 0 {
		limit = 0
	}
	if limit > 256 {
		limit = 256
	}
	return &Meter{limit: limit, s: Snapshot{Devices: make(map[ID]Counts)}}
}
func add(c Counts, b bool) Counts {
	c.Total++
	if b {
		c.Blocked++
	}
	return c
}
func (m *Meter) Record(id ID, blocked bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.s.Total = add(m.s.Total, blocked)
	if id != 0 {
		v, ok := m.s.Devices[id]
		if ok || len(m.s.Devices) < m.limit {
			m.s.Devices[id] = add(v, blocked)
			return
		}
	}
	m.s.Unattributed = add(m.s.Unattributed, blocked)
}
func (m *Meter) Snapshot() Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.s
	s.Devices = make(map[ID]Counts, len(m.s.Devices))
	for k, v := range m.s.Devices {
		s.Devices[k] = v
	}
	return s
}
