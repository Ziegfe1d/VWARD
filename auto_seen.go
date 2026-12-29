package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const autoMaxSeen = autoMaxGroups * nativeListLimit
const autoSeenMaxBytes = 4 * 1024 * 1024

type autoSeenState struct {
	Schema  int              `json:"schema"`
	Clean   bool             `json:"clean"`
	Saved   int64            `json:"saved"`
	Entries map[string]int64 `json:"entries"`
}
type autoSeenBook struct {
	mu             sync.Mutex
	path           string
	entries        map[string]int64
	prev, lastSave time.Time
	storageOK      bool
	captureFailed  bool
	observing      bool
}

func newAutoSeenBook(path string, now time.Time) *autoSeenBook {
	b := &autoSeenBook{path: path, entries: map[string]int64{}, prev: now, storageOK: true}
	if path == "" {
		return b
	} // test-only in-memory book
	if f, e := os.Open(path); e == nil {
		raw, e := io.ReadAll(io.LimitReader(f, autoSeenMaxBytes+1))
		f.Close()
		var s autoSeenState
		if e == nil && len(raw) <= autoSeenMaxBytes && json.Unmarshal(raw, &s) == nil && s.Schema == 1 && s.Clean && s.Saved > 0 && now.Unix() >= s.Saved && now.Unix()-s.Saved <= int64(48*time.Hour/time.Second) && len(s.Entries) <= autoMaxSeen {
			// All-or-nothing receipt. Corrupt/future/malformed state starts a new window.
			ok := true
			for d, v := range s.Entries {
				if !autoHost(d) || v <= 0 || v > s.Saved {
					ok = false
					break
				}
			}
			if ok {
				b.entries = s.Entries
				if b.entries == nil {
					b.entries = map[string]int64{}
				}
			}
		}
	}
	// Unclean termination, missing state, clock gap or unverified storage is
	// never evidence that a currently existing domain was unused.
	b.flush(now, false, true)
	return b
}
func (b *autoSeenBook) clock(now time.Time) {
	if !b.prev.IsZero() {
		wall := now.UnixNano() - b.prev.UnixNano()
		elapsed := now.Sub(b.prev).Nanoseconds()
		diff := wall - elapsed
		if wall < -int64(5*time.Minute) || diff > int64(5*time.Minute) || diff < -int64(5*time.Minute) {
			for d := range b.entries {
				b.entries[d] = now.Unix()
			}
		}
	}
	if now.After(b.prev) || now.Sub(b.prev) < -5*time.Minute {
		b.prev = now
	}
}
func (b *autoSeenBook) sync(m map[string]*fqdnList, base, tun string, now time.Time) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.clock(now)
	next := make(map[string]int64)
	for _, g := range m {
		if !usableAuto(g, base, tun) {
			continue
		}
		for _, d := range g.Includes {
			if !autoHost(d) || len(next) >= autoMaxSeen {
				continue
			}
			v, ok := b.entries[d]
			if !ok || v <= 0 || v > now.Unix() {
				v = now.Unix()
			}
			next[d] = v
		}
	}
	b.entries = next
}
func (b *autoSeenBook) observe(d string, now time.Time) {
	if b == nil {
		return
	}
	d = strings.TrimSuffix(strings.ToLower(d), ".")
	if !validHost(d) {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.clock(now)
	b.observing = true
	// A query below a parent FQDN is use of that parent. At most one hash lookup
	// per DNS label; do not walk groups or allocate an unbounded query history.
	for k := d; ; {
		if v, ok := b.entries[k]; ok && now.Unix() > v {
			b.entries[k] = now.Unix()
		}
		i := strings.IndexByte(k, '.')
		if i < 0 {
			break
		}
		k = k[i+1:]
	}
}
func (b *autoSeenBook) stale(d string, now time.Time) bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.clock(now)
	v, ok := b.entries[d]
	return b.storageOK && !b.captureFailed && b.observing && ok && v > 0 && now.Year() >= 2020 && time.Unix(v, 0).AddDate(0, 0, 30).Before(now)
}
func (b *autoSeenBook) flush(now time.Time, clean, force bool) {
	if b == nil || b.path == "" {
		return
	}
	b.mu.Lock()
	b.clock(now)
	if !force && !b.lastSave.IsZero() && now.Sub(b.lastSave) < 24*time.Hour {
		b.mu.Unlock()
		return
	}
	b.lastSave = now
	entries := make(map[string]int64, len(b.entries))
	for k, v := range b.entries {
		entries[k] = v
	}
	s := autoSeenState{Schema: 1, Saved: now.Unix(), Clean: clean && !b.captureFailed, Entries: entries}
	b.mu.Unlock()
	setStorage := func(ok bool) { b.mu.Lock(); b.storageOK = ok; b.mu.Unlock() }
	raw, e := json.Marshal(s)
	if e != nil || len(raw) > autoSeenMaxBytes {
		setStorage(false)
		return
	}
	// Do not write through links; replace a private regular state file atomically.
	if st, e := os.Lstat(b.path); e == nil && (!st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0) {
		setStorage(false)
		return
	}
	f, e := os.CreateTemp(filepath.Dir(b.path), ".auto-seen-")
	if e != nil {
		setStorage(false)
		return
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(raw); e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e == nil {
		e = ce
	}
	if e == nil {
		e = os.Rename(f.Name(), b.path)
	}
	if e == nil {
		if dir, de := os.Open(filepath.Dir(b.path)); de == nil {
			e = dir.Sync()
			dir.Close()
		} else {
			e = de
		}
	}
	setStorage(e == nil)
}

func (b *autoSeenBook) captureFailure() {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.captureFailed = true
}
