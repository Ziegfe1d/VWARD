package filtermeter

import (
	"sync"
	"testing"
)

func TestAccounting(t *testing.T) {
	m := New(2)
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); m.Record(1, true); m.Record(2, false); m.Record(0, true) }()
	}
	wg.Wait()
	m.Record(3, false)
	s := m.Snapshot()
	if s.Total != (Counts{301, 200}) || s.Unattributed != (Counts{101, 100}) || s.Devices[1] != (Counts{100, 100}) || s.Devices[2] != (Counts{100, 0}) || len(s.Devices) != 2 {
		t.Fatal(s)
	}
	delete(s.Devices, 1)
	if len(m.Snapshot().Devices) != 2 {
		t.Fatal("shared snapshot")
	}
}
