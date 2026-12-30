package main

import (
	"testing"
	"time"
)

func failoverNodes() []node {
	return []node{{Name: "us1", Country: "US"}, {Name: "de1", Country: "DE"}, {Name: "unknown"}, {Name: "fi1", Country: "FI"}, {Name: "de2", Country: "DE"}, {Name: "fi2", Country: "FI"}}
}
func expectFailoverNode(t *testing.T, s *failoverState, want string) {
	t.Helper()
	n, ok := s.current()
	if !ok || n.Name != want {
		t.Fatalf("node=%q ok=%t want=%s", n.Name, ok, want)
	}
}
func TestFailoverCountryCycle(t *testing.T) {
	for _, cross := range []bool{false, true} {
		c := defaults()
		c.Country = "DE"
		c.AutoCountry = cross
		s := newFailoverState(failoverNodes(), c)
		expectFailoverNode(t, &s, "de1")
		s.failedNode()
		expectFailoverNode(t, &s, "de2")
		s.failedNode()
		if !cross {
			expectFailoverNode(t, &s, "de1")
			continue
		}
		expectFailoverNode(t, &s, "fi1")
		s.failedNode()
		expectFailoverNode(t, &s, "fi2")
		s.failedNode()
		expectFailoverNode(t, &s, "us1")
		s.failedNode()
		expectFailoverNode(t, &s, "de1")
	}
}
func TestFailoverDisabledAndManual(t *testing.T) {
	c := defaults()
	c.Country = "DE"
	c.AutoServer = false
	s := newFailoverState(failoverNodes(), c)
	s.failedNode()
	expectFailoverNode(t, &s, "de1")
	s.manualNext()
	expectFailoverNode(t, &s, "de2")
	s.failedNode()
	expectFailoverNode(t, &s, "de2")
	c.Country = "FI"
	s = newFailoverState(failoverNodes(), c)
	expectFailoverNode(t, &s, "fi1")
}
func TestFailoverMissingPreferred(t *testing.T) {
	c := defaults()
	c.Country = "GB"
	s := newFailoverState(failoverNodes(), c)
	if _, ok := s.current(); ok {
		t.Fatal("unexpected fallback")
	}
	c.AutoCountry = true
	s = newFailoverState(failoverNodes(), c)
	expectFailoverNode(t, &s, "de1")
}
func TestFailoverFallbackSuccessAndManual(t *testing.T) {
	c := defaults()
	c.Country = "DE"
	c.AutoCountry = true
	s := newFailoverState(failoverNodes(), c)
	s.failedNode()
	s.failedNode()
	expectFailoverNode(t, &s, "fi1")
	s.healthyNode()
	s.failedNode()
	expectFailoverNode(t, &s, "de1")
	s.failedNode()
	s.failedNode()
	expectFailoverNode(t, &s, "fi2")
	s.manualNext()
	expectFailoverNode(t, &s, "fi1")
	s = newFailoverState(failoverNodes(), c)
	expectFailoverNode(t, &s, "de1")
}
func TestFailoverLatency(t *testing.T) {
	c := defaults()
	c.MaxHealthLatencyMS = 500
	c.Country = "DE"
	s := newFailoverState(failoverNodes(), c)
	for _, ms := range []int{600, 700, 400, 800, 900} {
		if s.overLatency(time.Duration(ms) * time.Millisecond) {
			t.Fatalf("spike caused switch: %d", ms)
		}
	}
	if !s.overLatency(501 * time.Millisecond) {
		t.Fatal("third slow check did not trigger")
	}
	s.failedNode()
	expectFailoverNode(t, &s, "de2")
	if s.overLatency(time.Second) {
		t.Fatal("previous node slow count leaked")
	}
	c.MaxHealthLatencyMS = 0
	s = newFailoverState(failoverNodes(), c)
	for i := 0; i < 5; i++ {
		if s.overLatency(time.Second) {
			t.Fatal("disabled latency triggered")
		}
	}
}
