package main

import "fmt"

// A VWARD soft budget for growing native configuration. KeeneticOS 5.2
// release notes (NDM-4927) advertise a 512 KB configuration limit, but the
// rendered CLI byte count is not a measurement of serialized startup-config,
// and older firmware limits are not established. Use 448 KiB with a 4 KiB
// per-transaction reserve, not a purported hardware or firmware limit.
// This intentionally applies conservatively even on unknown firmware; users
// may still inspect and remove entries. There is no additional router query.
const nativeGrowthSoftBudget = 448 * 1024
const nativeGrowthReserve = 4 * 1024

func nativeGrowthAllowed(rawBytes int) error {
	if rawBytes > nativeGrowthSoftBudget-nativeGrowthReserve {
		return fmt.Errorf("мягкий бюджет VWARD: running-config %d байт, рост приостановлен (ориентир %d байт с запасом %d; не точный лимит прошивки)", rawBytes, nativeGrowthSoftBudget, nativeGrowthReserve)
	}
	return nil
}
