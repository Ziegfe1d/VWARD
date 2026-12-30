package main

import (
	"errors"
	"sort"
	"strings"
	"time"
)

func validateFailover(c configuration) error {
	if c.AutoCountry && !c.AutoServer {
		return errors.New("смена страны требует автоматической смены сервера")
	}
	if c.MaxHealthLatencyMS != 0 && (c.MaxHealthLatencyMS < 100 || c.MaxHealthLatencyMS > 5000) {
		return errors.New("порог HTTPS-отклика: 0 (выкл) или 100–5000 мс")
	}
	return nil
}

// One daemon-owned state; ordered preferred country first, followed by
// known alternatives. No persistence of fallback and no additional checks.
// Each attempted node is marked once per failure cycle. A successful
// timely check starts a new cycle; exhausting all candidates starts another.
type failoverState struct {
	candidates []node
	preferred  string
	autoServer bool
	maxLatency time.Duration
	index      int
	failed     []bool
	slow       int
}

func newFailoverState(nodes []node, c configuration) failoverState {
	preferred := strings.ToUpper(c.Country)
	s := failoverState{preferred: preferred, autoServer: c.AutoServer, maxLatency: time.Duration(c.MaxHealthLatencyMS) * time.Millisecond, index: -1}
	s.candidates = countryNodes(nodes, preferred)
	if c.AutoServer && c.AutoCountry {
		var other []node
		for _, n := range nodes {
			if n.Country != "" && n.Country != preferred {
				other = append(other, n)
			}
		}
		sort.SliceStable(other, func(i, j int) bool { return other[i].Country < other[j].Country })
		s.candidates = append(s.candidates, other...)
	}
	s.failed = make([]bool, len(s.candidates))
	if len(s.candidates) > 0 {
		s.index = 0
	}
	return s
}
func (s *failoverState) current() (node, bool) {
	if s.index < 0 || s.index >= len(s.candidates) {
		return node{}, false
	}
	return s.candidates[s.index], true
}
func (s *failoverState) healthyNode() { clear(s.failed) }
func (s *failoverState) failedNode() {
	s.slow = 0
	if !s.autoServer || s.index < 0 {
		return
	}
	s.failed[s.index] = true
	// A preferred server's failure uses the next untried preferred
	// server (wrapping in subscription order); a failed fallback after a
	// healthy period first retries the preferred country.
	if s.candidates[s.index].Country == s.preferred {
		for i := 1; i < len(s.candidates); i++ {
			j := nextIndex(len(s.candidates), s.index+i-1)
			if !s.failed[j] && s.candidates[j].Country == s.preferred {
				s.index = j
				return
			}
		}
	}
	for j, n := range s.candidates {
		if !s.failed[j] && n.Country == s.preferred {
			s.index = j
			return
		}
	}
	for j := range s.candidates {
		if !s.failed[j] {
			s.index = j
			return
		}
	}
	clear(s.failed)
	s.index = 0
}
func (s *failoverState) manualNext() {
	n, ok := s.current()
	if !ok {
		return
	}
	clear(s.failed)
	s.slow = 0
	for i := 1; i <= len(s.candidates); i++ {
		j := (s.index + i) % len(s.candidates)
		if s.candidates[j].Country == n.Country {
			s.index = j
			return
		}
	}
}
func (s *failoverState) overLatency(elapsed time.Duration) bool {
	if !s.autoServer || s.maxLatency == 0 || elapsed <= s.maxLatency {
		s.slow = 0
		return false
	}
	s.slow++
	return s.slow >= 3
}
