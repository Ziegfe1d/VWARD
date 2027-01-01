package diagnostic

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
)

const emptyEventJSON = `{"schema":1,"scope":"synthetic","state":"known","counts":{"vpn-started":0,"vpn-stopped":0,"backend-health-pass":0,"backend-health-fail":0,"ads-started":0,"ads-stopped":0,"pending-detected":0,"config-saved":0,"native-conflict":0,"unknown-event":0}}`

func renderEvents(t testing.TB, s EventSnapshot) []byte {
	t.Helper()
	r, err := SummarizeEvents(s)
	if err != nil {
		t.Fatal(err)
	}
	b, err := r.JSON()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestEventSummaryCompleteEmpty(t *testing.T) {
	b := renderEvents(t, EventSnapshot{Complete: true, AsOf: 1, WindowSeconds: 86400})
	if string(b) != emptyEventJSON {
		t.Fatalf("unexpected empty summary: %s", b)
	}
	if _, err := (EventSummary{}).JSON(); !errors.Is(err, ErrHold) {
		t.Fatal("invalid zero summary rendered")
	}
}

func TestEventSummaryOrderAndMultiplicity(t *testing.T) {
	s := EventSnapshot{Complete: true, AsOf: 100, WindowSeconds: 10, Events: []Event{
		{Code: EventUnknown, At: 90},
		{Code: EventVPNStarted, At: 100},
		{Code: EventVPNStarted, At: 100},
		{Code: EventBackendHealthFail, At: 95},
	}}
	want := strings.Replace(emptyEventJSON, `"vpn-started":0`, `"vpn-started":2`, 1)
	want = strings.Replace(want, `"backend-health-fail":0`, `"backend-health-fail":1`, 1)
	want = strings.Replace(want, `"unknown-event":0`, `"unknown-event":1`, 1)
	if b := renderEvents(t, s); string(b) != want {
		t.Fatalf("unexpected count or order: %s", b)
	}
	s.Events[0], s.Events[3] = s.Events[3], s.Events[0]
	if b := renderEvents(t, s); string(b) != want {
		t.Fatal("input order affected summary")
	}
}

func TestEventSummaryIncompleteUnknown(t *testing.T) {
	const want = `{"schema":1,"scope":"synthetic","state":"unknown","counts":null}`
	s := EventSnapshot{AsOf: 100, WindowSeconds: 50}
	if b := renderEvents(t, s); string(b) != want {
		t.Fatalf("incomplete empty summary: %s", b)
	}
	s.Events = []Event{{Code: EventVPNStarted, At: 75}}
	if b := renderEvents(t, s); string(b) != want {
		t.Fatalf("incomplete partial summary: %s", b)
	}
}

func TestEventSummaryRejectsInvalidAndLimits(t *testing.T) {
	valid := EventSnapshot{Complete: true, AsOf: 100000, WindowSeconds: 86400}
	valid.Events = make([]Event, 256)
	for i := range valid.Events {
		valid.Events[i] = Event{Code: EventVPNStarted, At: valid.AsOf}
	}
	if b := renderEvents(t, valid); !bytes.Contains(b, []byte(`"vpn-started":256`)) {
		t.Fatalf("wrong boundary count: %s", b)
	}
	renderEvents(t, EventSnapshot{Complete: true, AsOf: 1, WindowSeconds: 1, Events: []Event{{Code: EventUnknown, At: 1}}})
	renderEvents(t, EventSnapshot{Complete: true, AsOf: ^uint64(0), WindowSeconds: 1, Events: []Event{{Code: EventUnknown, At: ^uint64(0)-1}}})
	renderEvents(t, EventSnapshot{Complete: true, AsOf: 100000, WindowSeconds: 86400, Events: []Event{{Code: EventUnknown, At: 13600}}})
	for _, tc := range []struct {
		name string
		s EventSnapshot
	}{
		{"zero reference", EventSnapshot{WindowSeconds: 1}},
		{"zero window", EventSnapshot{AsOf: 1}},
		{"oversize window", EventSnapshot{AsOf: 1, WindowSeconds: 86401}},
		{"too many", EventSnapshot{AsOf: valid.AsOf, WindowSeconds: 86400, Events: append(valid.Events, Event{Code: EventVPNStarted, At: valid.AsOf})}},
		{"invalid code", EventSnapshot{AsOf: 5, WindowSeconds: 1, Events: []Event{{Code: EventCode(255), At: 5}}}},
		{"future", EventSnapshot{AsOf: 5, WindowSeconds: 1, Events: []Event{{Code: EventUnknown, At: 6}}}},
		{"zero event time", EventSnapshot{AsOf: 1, WindowSeconds: 10, Events: []Event{{Code: EventUnknown}}}},
		{"older than window", EventSnapshot{AsOf: 100000, WindowSeconds: 86400, Events: []Event{{Code: EventUnknown, At: 13599}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, complete := range []bool{false, true} {
				s := tc.s
				s.Complete = complete
				r, err := SummarizeEvents(s)
				if !errors.Is(err, ErrHold) {
					t.Fatalf("expected HOLD, got %v", err)
				}
				if _, err = r.JSON(); !errors.Is(err, ErrHold) {
					t.Fatal("invalid summary rendered")
				}
			}
		})
	}
}

func TestEventSummaryDeterministicAndConcurrent(t *testing.T) {
	s := EventSnapshot{Complete: true, AsOf: 1, WindowSeconds: 1, Events: []Event{{Code: EventConfigSaved, At: 1}}}
	r, err := SummarizeEvents(s)
	if err != nil {
		t.Fatal(err)
	}
	want, err := r.JSON()
	if err != nil {
		t.Fatal(err)
	}
	// The summary must not retain caller-owned slice storage.
	s.Events[0].Code = EventNativeConflict
	b, err := r.JSON()
	if err != nil || !bytes.Equal(b, want) {
		t.Fatal("summary changed when source mutated")
	}
	b[0] = 'X'
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b, err := r.JSON()
			if err != nil || !bytes.Equal(b, want) {
				t.Error("non-deterministic concurrent render")
			}
		}()
	}
	wg.Wait()
}

func TestEventJSONAllowlistAndBounded(t *testing.T) {
	codes := []EventCode{EventVPNStarted, EventVPNStopped, EventBackendHealthPass, EventBackendHealthFail, EventADSStarted, EventADSStopped, EventPendingDetected, EventConfigSaved, EventNativeConflict, EventUnknown}
	labels := strings.Fields("vpn-started vpn-stopped backend-health-pass backend-health-fail ads-started ads-stopped pending-detected config-saved native-conflict unknown-event")
	s := EventSnapshot{Complete: true, AsOf: 123456789, WindowSeconds: 1}
	for i, code := range codes {
		for j := 0; j <= i; j++ {
			s.Events = append(s.Events, Event{Code: code, At: s.AsOf})
		}
	}
	b := renderEvents(t, s)
	if len(b) > 4096 || bytes.Contains(b, []byte("123456789")) {
		t.Fatal("output exceeded bounds or exposed exact logical time")
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil || len(m) != 4 {
		t.Fatal("unexpected outer schema")
	}
	if string(m["schema"]) != "1" || string(m["scope"]) != `"synthetic"` || string(m["state"]) != `"known"` {
		t.Fatal("unexpected schema, scope or state")
	}
	var counts map[string]uint16
	if err := json.Unmarshal(m["counts"], &counts); err != nil || len(counts) != len(labels) {
		t.Fatal("unexpected counts schema")
	}
	for i, label := range labels {
		if counts[label] != uint16(i+1) {
			t.Errorf("unexpected label/count %s", label)
		}
	}
}

func BenchmarkSummarizeEvents(b *testing.B) {
	s := EventSnapshot{Complete: true, AsOf: 1, WindowSeconds: 1, Events: make([]Event, 256)}
	for i := range s.Events {
		s.Events[i] = Event{Code: EventVPNStarted, At: 1}
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := SummarizeEvents(s); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRenderEventSummary(b *testing.B) {
	r, err := SummarizeEvents(EventSnapshot{Complete: true, AsOf: 1, WindowSeconds: 1})
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := r.JSON(); err != nil {
			b.Fatal(err)
		}
	}
}
