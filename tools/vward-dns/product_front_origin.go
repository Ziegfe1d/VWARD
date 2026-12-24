package main

// The ordinary origin is historical evidence for exactly one previously
// activated selection, not an active route, a health vote or a permission to
// rewrite a native FQDN group. It lives in private /tmp, not flash.
import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const frontOriginName = "ordinary-origin.v1"

func frontBoot() string {
	raw, e := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if e != nil || len(raw) != 37 || raw[36] != '\n' {
		return ""
	}
	return string(raw[:36])
}
func frontOriginKey(d *frontDispatch, o frontOwner, stamp, boot string) string {
	if d == nil || !digestOK(d.selection) || !digestOK(d.native.ConfigSHA) || d.native.State != "observed" || boot == "" || stamp == "" || d.statusIndex <= 0 || d.statusDevice == "" {
		return ""
	}
	dev := d.native.OrdinaryDevice
	if d.dohViaVPN {
		dev = d.native.VPNDevice
	}
	if d.statusDevice != dev {
		return ""
	}
	raw, _ := json.Marshal(d.native) // primitive fields only, deterministic
	fields := []string{boot, o.Segment, o.Profile, stamp, d.selection, string(raw), dev, strconv.Itoa(d.statusIndex)}
	if d.mixedRoutes != nil {
		if d.mixedVPNDevice != d.native.VPNDevice || d.mixedVPNIndex <= 0 {
			return ""
		}
		routes, _ := json.Marshal(d.mixedRoutes)
		fields = append(fields, string(routes), d.mixedVPNDevice, strconv.Itoa(d.mixedVPNIndex))
	}
	return frontStampDigest(strings.Join(fields, "\x00"))
}
func saveFrontOrigin(dir, key string, ids map[string]bool, now time.Time) error {
	if !digestOK(key) || len(ids) == 0 {
		return errors.New("unverified origin")
	}
	rows := make([]string, 0, len(ids))
	for id := range ids {
		rows = append(rows, id)
	}
	sort.Strings(rows)
	body := strconv.FormatInt(now.Unix(), 10) + "\n" + strings.Join(rows, "\n") + "\n"
	return frontAtomic(dir, frontOriginName, []byte(frontStampDigest(key+"\n"+body)+"\n"+body))
}
func readFrontOrigin(dir, key string, now time.Time) (map[string]bool, time.Time) {
	if !digestOK(key) {
		return nil, time.Time{}
	}
	b, e := readGlobalFile(filepath.Join(dir, frontOriginName), 8192)
	if e != nil {
		return nil, time.Time{}
	}
	sum, body, ok := strings.Cut(string(b), "\n")
	if !ok || !strings.HasSuffix(body, "\n") || sum != frontStampDigest(key+"\n"+body) {
		return nil, time.Time{}
	}
	rows := strings.Split(strings.TrimSuffix(body, "\n"), "\n")
	if len(rows) < 2 || len(rows) > 65 {
		return nil, time.Time{}
	}
	t, e := strconv.ParseInt(rows[0], 10, 64)
	if e != nil || t <= 0 || t > now.Unix() || t <= now.Add(-24*time.Hour).Unix() {
		return nil, time.Time{}
	}
	ids := map[string]bool{}
	for _, id := range rows[1:] {
		if id == "" || len(id) > 63 || ids[id] {
			return nil, time.Time{}
		}
		ids[id] = true
	}
	// Once admitted, use a monotonic duration within this process.
	return ids, now.Add(time.Unix(t, 0).Add(24 * time.Hour).Sub(now))
}

// Do not reuse a success/failure counter or a live lease. No network request
// for an unrecorded service, opposite interface, or changed selection.
func rearmFrontOrigin(d *frontDispatch, ids map[string]bool, allowed func(string) bool) *frontDoHFallback {
	if d == nil || d.plan == nil || len(ids) == 0 {
		return nil
	}
	out := &frontDoHFallback{origin: map[string]bool{}, states: map[string]*scopedFallbackState{}}
	for _, s := range d.plan.Services() {
		if ids[s.ID] && frontEligibleFallback(s.Mode, d.serviceVPN(s.ID)) && d.plan.OrdinaryHealthy(s.ID, frontOrdinary(d, s.ID), allowed) {
			out.origin[s.ID] = true
		}
	}
	if len(out.origin) == 0 {
		return nil
	}
	return out
}

// Real newly constructed selected clients are exercised before activation.
// A formerly healthy selection can restart during an outage only with
// verified same-boot history, fresh service success on its ordinary path,
// and full independent native reobservation. Votes always start from zero.
func admitFrontSelection(d, prev *frontDispatch, previous bool, dir, key string, allowed func(string) bool, reobserve func() bool) error {
	d.fallback = nil
	healthy := d.plan.AllHealthy(allowed)
	var expiry time.Time
	if prev != nil && prev.plan == nil && healthy {
		d.fallback = prepareFrontDoHFallback(d, prev, allowed)
	} else if previous && prev == nil {
		ids, until := readFrontOrigin(dir, key, time.Now())
		d.fallback = rearmFrontOrigin(d, ids, allowed)
		expiry = until
	}
	if !healthy && d.fallback == nil {
		return errors.New("selected DoH path unverified")
	}
	if !reobserve() {
		d.fallback = nil
		return errors.New("DoH handoff topology changed")
	}
	if d.fallback != nil && !expiry.IsZero() {
		// Private state has a single stock writer under listener.lock. We
		// do not extend the validity interval during this handoff.
		if !time.Now().Before(expiry) {
			d.fallback = nil
			return errors.New("ordinary origin expired")
		}
		d.fallback.originUntil = expiry
	}
	return nil
}
