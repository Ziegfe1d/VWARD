package filterprofile

import "testing"

func TestResourceGate(t *testing.T) {
	b := Budget{Architecture: "mips", RAMReserve: 32 << 20, DiskReserve: 4 << 20, MaxP95us: 5000, MaxP99us: 15000, MaxCPUPercent: 70, TargetQPS: 30}
	m := Evidence{Architecture: "mips", MinFreeRAM: 48 << 20, PeakReloadRAM: 8 << 20, FreeDisk: 8 << 20, StagingBytes: 2 << 20, P95us: 800, P99us: 1500, CPUPercent: 50, QPS: 40, TunnelBaseline: true, TwoGenerations: true}
	if r := b.Check(m); r != "within_measured_budget" {
		t.Fatal(r)
	}
	for _, f := range []func(*Evidence){func(x *Evidence) { x.Architecture = "amd64" }, func(x *Evidence) { x.QPS = 29 }, func(x *Evidence) { x.PeakReloadRAM = 17 << 20 }, func(x *Evidence) { x.P95us = 5001 }, func(x *Evidence) { x.P99us = 15001 }, func(x *Evidence) { x.TunnelBaseline = false }, func(x *Evidence) { x.TwoGenerations = false }, func(x *Evidence) { x.FreeDisk = 2 << 20 }, func(x *Evidence) { x.CPUPercent = 71 }, func(x *Evidence) { x.P99us = 1 }} {
		q := m
		f(&q)
		if b.Check(q) == "within_measured_budget" {
			t.Fatal(q)
		}
	}
	if (Budget{}).Check(m) == "within_measured_budget" {
		t.Fatal("missing proof")
	}
}
