package labreport

import "vward/internal/diagnostic"

func Diagnostic() (diagnostic.Report, error) {
	return diagnostic.Build(diagnostic.Snapshot{
		AsOf: 1000, Version: diagnostic.Version{Known: true, Major: 2},
		Mode: diagnostic.ModeVPN, Model: diagnostic.ModelUnknown, Arch: diagnostic.ArchUnknown,
		VPNBackend: diagnostic.Observation{Value: diagnostic.Unknown, Reason: diagnostic.Unavailable},
		TunnelIPv4ConflictFree: fixtureTunnelObservation(nativeFixtureRaw, true, 1000, 699),
		DomainPending: diagnostic.Observation{Value: diagnostic.Disabled, Reason: diagnostic.DisabledReason, At: 1000},
		IPPending: diagnostic.Observation{Value: diagnostic.Unknown, Reason: diagnostic.Timeout},
		DomainGroupCount: diagnostic.Metric{Known: true, At: 1000, Count: 0},
	})
}

func Events() (diagnostic.EventSummary, error) {
	// Incomplete supplied observations are unknown, not an empty real log.
	return diagnostic.SummarizeEvents(diagnostic.EventSnapshot{
		Complete: false, AsOf: 1000, WindowSeconds: 60,
	})
}

