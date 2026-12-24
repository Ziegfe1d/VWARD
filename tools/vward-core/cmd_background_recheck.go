package main

// Only the existing reconcile ticker uses this admission. Nothing here opens
// a socket, starts a process, creates a timer, or authorizes a route write.

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	backgroundRoundCap    = 72 // prior 00:00–06:00, one round per five-minute tick
	backgroundBurst       = 3  // a complete three-observation series may finish promptly
	backgroundRefill      = 20 * time.Minute
	backgroundMinGap      = 4 * time.Minute
	backgroundEndpointCap = 8          // no more endpoints of a round than the old owned-name batch
	backgroundRateLimit   = 256 * 1024 // bytes/s combined RX/TX, per observed interface
	backgroundMemoryKiB   = 20 * 1024
	backgroundReceiptAge  = 150 // seconds of boot uptime, not wall-clock mtime
)

// The budget is deliberately process-local: a restart discards observations
// and earned tokens, never grants new ones. The longer refill interval reserves
// carry-in headroom so the combined allowance stays bounded across restarts,
// without a new persistent writer.
type backgroundBudget struct {
	tick               time.Duration
	attempts           []time.Time
	tokens             int
	refillAt, lastTick time.Time
}

func (b *backgroundBudget) reserve(now time.Time) bool {
	tick := b.tick
	if tick <= 0 {
		tick = 5 * time.Minute
	}
	if tick > 6*time.Hour {
		return false
	}
	capRounds := min(backgroundRoundCap, int(6*time.Hour/tick))
	// Even across process restarts no fresh tokens are minted. Reserve
	// headroom for the largest carry-in burst in any 24-hour window.
	burst := min(backgroundBurst, capRounds)
	perDay := max(1, capRounds-burst)
	spacingMinutes := (24*60 + perDay - 1) / perDay
	refill := max(backgroundRefill, 4*tick, time.Duration(spacingMinutes)*time.Minute)
	gap := max(backgroundMinGap, tick-time.Second)
	if now.IsZero() || !b.lastTick.IsZero() && now.Before(b.lastTick) {
		return false
	}
	b.lastTick = now
	if b.refillAt.IsZero() {
		b.refillAt = now
		b.tokens = 0
	}
	if n := int(now.Sub(b.refillAt) / refill); n > 0 {
		b.tokens = min(burst, b.tokens+n)
		b.refillAt = b.refillAt.Add(time.Duration(n) * refill)
	}
	i := 0
	for i < len(b.attempts) && !b.attempts[i].After(now.Add(-24*time.Hour)) {
		i++
	}
	if i > 0 {
		b.attempts = append(b.attempts[:0], b.attempts[i:]...)
	}
	if len(b.attempts) >= capRounds || b.tokens < 1 {
		return false
	}
	if n := len(b.attempts); n > 0 && now.Sub(b.attempts[n-1]) < gap {
		return false
	}
	b.tokens--
	b.attempts = append(b.attempts, now)
	return true
}

type backgroundLink struct{ index, rx, tx uint64 }
type backgroundSample struct {
	at                           time.Time
	memoryKiB, cpuTotal, cpuIdle uint64
	wan, lan                     backgroundLink
}

func backgroundLoadReason(prev, now backgroundSample, maxGap time.Duration) string {
	elapsed := now.at.Sub(prev.at)
	if prev.at.IsZero() || now.at.IsZero() || elapsed < time.Second || elapsed > maxGap {
		return "load_sample_stale"
	}
	if now.memoryKiB < backgroundMemoryKiB {
		return "memory_reserve"
	}
	if prev.cpuTotal == 0 || now.cpuTotal <= prev.cpuTotal || now.cpuIdle < prev.cpuIdle || now.cpuIdle-prev.cpuIdle > now.cpuTotal-prev.cpuTotal {
		return "cpu_sample_unknown"
	}
	if float64(now.cpuIdle-prev.cpuIdle)/float64(now.cpuTotal-prev.cpuTotal) < 0.5 {
		return "cpu_busy"
	}
	for _, pair := range [][2]backgroundLink{{prev.wan, now.wan}, {prev.lan, now.lan}} {
		a, b := pair[0], pair[1]
		if a.index == 0 || b.index != a.index || b.rx < a.rx || b.tx < a.tx {
			return "interface_sample_unknown"
		}
		if (float64(b.rx-a.rx)+float64(b.tx-a.tx))/elapsed.Seconds() > backgroundRateLimit {
			return "client_traffic_busy"
		}
	}
	return ""
}
func backgroundNumber(s string) (uint64, error) {
	return strconv.ParseUint(strings.TrimSpace(s), 10, 64)
}

func backgroundBounded(path string, n int64) (string, error) {
	f, e := os.Open(path)
	if e != nil {
		return "", e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, n+1))
	if e != nil || int64(len(b)) > n {
		return "", fmt.Errorf("unreadable or oversized sample")
	}
	return string(b), nil
}
func backgroundReadNumber(path string) (uint64, error) {
	s, e := backgroundBounded(path, 128)
	if e != nil {
		return 0, e
	}
	return backgroundNumber(s)
}
func backgroundReadLink(dev string) (backgroundLink, error) {
	if dev == "" || len(dev) > 15 || dev == "." || dev == ".." || strings.ContainsAny(dev, "/\\\x00\r\n\t ") {
		return backgroundLink{}, fmt.Errorf("invalid interface")
	}
	root := filepath.Join("/sys/class/net", dev)
	idx, e := backgroundReadNumber(filepath.Join(root, "ifindex"))
	if e != nil || idx == 0 {
		return backgroundLink{}, fmt.Errorf("ifindex unavailable")
	}
	rx, e := backgroundReadNumber(filepath.Join(root, "statistics/rx_bytes"))
	if e != nil {
		return backgroundLink{}, e
	}
	tx, e := backgroundReadNumber(filepath.Join(root, "statistics/tx_bytes"))
	if e != nil {
		return backgroundLink{}, e
	}
	end, e := backgroundReadNumber(filepath.Join(root, "ifindex"))
	if e != nil || end != idx {
		return backgroundLink{}, fmt.Errorf("interface replaced")
	}
	return backgroundLink{idx, rx, tx}, nil
}

func backgroundCPU() (uint64, uint64, error) {
	f, e := os.Open("/proc/stat")
	if e != nil {
		return 0, 0, e
	}
	defer f.Close()
	// Only the aggregate CPU line, never all per-core interrupt accounting.
	b := make([]byte, 1024)
	n, e := f.Read(b)
	if e != nil && e != io.EOF {
		return 0, 0, e
	}
	line, _, ok := strings.Cut(string(b[:n]), "\n")
	fields := strings.Fields(line)
	if !ok || len(fields) < 9 || fields[0] != "cpu" {
		return 0, 0, fmt.Errorf("CPU sample incomplete")
	}
	var total, idle uint64
	for i := 1; i <= 8; i++ {
		v, e := backgroundNumber(fields[i])
		if e != nil || ^uint64(0)-total < v {
			return 0, 0, fmt.Errorf("invalid CPU counter")
		}
		total += v
		if i == 4 {
			idle = v
		}
	}
	return total, idle, nil
}
func backgroundMemory() (uint64, error) {
	s, e := backgroundBounded("/proc/meminfo", 8192)
	if e != nil {
		return 0, e
	}
	for _, line := range strings.Split(s, "\n") {
		f := strings.Fields(line)
		if len(f) == 3 && f[0] == "MemAvailable:" && f[2] == "kB" {
			return backgroundNumber(f[1])
		}
	}
	return 0, fmt.Errorf("memory reserve unavailable")
}
func backgroundReadSample(wan, lan string) (backgroundSample, error) {
	var s backgroundSample
	var e error
	s.wan, e = backgroundReadLink(wan)
	if e != nil {
		return s, e
	}
	s.lan, e = backgroundReadLink(lan)
	if e != nil {
		return s, e
	}
	if s.wan.index == s.lan.index {
		return s, fmt.Errorf("WAN and LAN ambiguous")
	}
	s.cpuTotal, s.cpuIdle, e = backgroundCPU()
	if e != nil {
		return s, e
	}
	s.memoryKiB, e = backgroundMemory()
	if e != nil {
		return s, e
	}
	s.at = time.Now()
	return s, nil
}

// A guard receipt is the volatile, completed observation of the existing WAN
// guard, not the old class label or the time a check was started. Reject a
// changed/incomplete frame, unexpected source, replay after reboot and stale time.
func backgroundOwnFile(path string) (string, bool) {
	a, e := os.Lstat(path)
	if e != nil || !a.Mode().IsRegular() || a.Mode().Perm()&0022 != 0 || a.Size() < 1 || a.Size() > 256 {
		return "", false
	}
	st, ok := a.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != uint32(os.Geteuid()) {
		return "", false
	}
	f, e := os.Open(path)
	if e != nil {
		return "", false
	}
	defer f.Close()
	b, e := f.Stat()
	if e != nil || !os.SameFile(a, b) || b.Size() != a.Size() {
		return "", false
	}
	raw, e := io.ReadAll(io.LimitReader(f, 257))
	if e != nil || int64(len(raw)) != a.Size() {
		return "", false
	}
	c, e := os.Lstat(path)
	if e != nil || !os.SameFile(b, c) || !c.ModTime().Equal(a.ModTime()) {
		return "", false
	}
	return string(raw), true
}
func backgroundGuardReceipt(state, last, wan string, uptime uint64) bool {
	s, ok := backgroundOwnFile(state)
	if !ok {
		return false
	}
	l, ok := backgroundOwnFile(last)
	if !ok {
		return false
	}
	rows := strings.Split(s, "\n")
	if len(rows) != 3 || rows[0] != "HEALTHY" || rows[2] != "" {
		return false
	}
	f := strings.Fields(rows[1])
	if len(f) != 3 || f[0] != "background-v1" || f[2] != wan {
		return false
	}
	checked, e := backgroundNumber(f[1])
	if e != nil || checked == 0 || checked > uptime || uptime-checked > backgroundReceiptAge {
		return false
	}
	began, e := backgroundNumber(l)
	return e == nil && began == checked
}
func backgroundMarkerAbsent(path string) bool { _, e := os.Lstat(path); return os.IsNotExist(e) }
func backgroundHealth(wan string) bool {
	// Fail closed on missing/unreadable telemetry or unfinished WAN check,
	// provider recovery, updater preparation or an active update transaction.
	for _, p := range []string{"/tmp/vward-wan-guard.lock.d", "/tmp/vward-wan-guard-rci-miss", "/tmp/vward-wan-guard-recovery/owned-down", "/tmp/vward-update-requested", "/tmp/vward-update.lock"} {
		if !backgroundMarkerAbsent(p) {
			return false
		}
	}
	raw, e := backgroundBounded("/proc/uptime", 128)
	if e != nil {
		return false
	}
	f := strings.Fields(raw)
	if len(f) != 2 {
		return false
	}
	up, _, _ := strings.Cut(f[0], ".")
	uptime, e := backgroundNumber(up)
	if e != nil {
		return false
	}
	return backgroundGuardReceipt("/tmp/vward-wan-guard.state", "/tmp/vward-wan-guard-recovery/last_check", wan, uptime)
}
