package filterprofile

// Budget is deployment-specific: positive values are required, not guessed
// from installed RAM. All byte counts are unsigned and checked by subtraction.
type Budget struct {
	Architecture  string `json:"arch"`
	RAMReserve    uint64 `json:"reserve_ram_bytes"`
	DiskReserve   uint64 `json:"reserve_disk_bytes"`
	MaxP95us      uint64 `json:"max_p95_us"`
	MaxP99us      uint64 `json:"max_p99_us"`
	MaxCPUPercent uint64 `json:"max_cpu_percent"`
	TargetQPS     uint64 `json:"target_qps"`
}

// MinFreeRAM is observed before candidate reload during representative VPN load.
// PeakReloadRAM is maximum additional memory with old and new generations live.
type Evidence struct {
	Architecture   string `json:"arch"`
	MinFreeRAM     uint64 `json:"min_available_ram_bytes"`
	PeakReloadRAM  uint64 `json:"peak_additional_reload_bytes"`
	FreeDisk       uint64 `json:"min_free_disk_bytes"`
	StagingBytes   uint64 `json:"staging_disk_bytes"`
	P95us          uint64 `json:"p95_us"`
	P99us          uint64 `json:"p99_us"`
	CPUPercent     uint64 `json:"cpu_percent"`
	QPS            uint64 `json:"qps"`
	TunnelBaseline bool   `json:"with_tunnel_baseline"`
	TwoGenerations bool   `json:"two_live_generations"`
}

func (b Budget) Check(e Evidence) string {
	switch b.Architecture {
	case "mips", "mipsle", "arm64", "amd64":
	default:
		return "incomplete"
	}
	if e.Architecture != b.Architecture || !e.TwoGenerations || !e.TunnelBaseline || b.RAMReserve == 0 || b.DiskReserve == 0 || b.MaxP95us == 0 || b.MaxP99us < b.MaxP95us || b.MaxCPUPercent == 0 || b.MaxCPUPercent > 100 || b.TargetQPS == 0 || e.MinFreeRAM == 0 || e.PeakReloadRAM == 0 || e.StagingBytes == 0 || e.FreeDisk == 0 || e.P95us == 0 || e.P99us < e.P95us || e.CPUPercent == 0 || e.CPUPercent > 100 || e.QPS == 0 {
		return "incomplete"
	}
	if e.MinFreeRAM < b.RAMReserve || e.PeakReloadRAM > e.MinFreeRAM-b.RAMReserve {
		return "memory_budget"
	}
	if e.FreeDisk < b.DiskReserve || e.StagingBytes > e.FreeDisk-b.DiskReserve {
		return "storage_budget"
	}
	if e.P95us > b.MaxP95us || e.P99us > b.MaxP99us || e.QPS < b.TargetQPS || e.CPUPercent > b.MaxCPUPercent {
		return "performance_budget"
	}
	return "within_measured_budget"
}
