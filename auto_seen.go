package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const autoMaxSeen = autoMaxGroups * nativeListLimit
const autoSeenMaxBytes = 4 * 1024 * 1024

type autoObservation struct {
	Group string `json:"group"`
	Seen  int64  `json:"seen"`
}

type autoSeenState struct {
	Schema  int                        `json:"schema"`
	Clean   bool                       `json:"clean"`
	Saved   int64                      `json:"saved"`
	Epoch   string                     `json:"epoch"`
	Entries map[string]autoObservation `json:"entries"`
}
type autoSeenBook struct {
	mu             sync.Mutex
	path           string
	entries        map[string]autoObservation
	epoch          string
	epochOK        bool
	prev, lastSave time.Time
	storageOK      bool
	captureFailed  bool
	observing      bool
}

func newAutoSeenBook(path string, now time.Time) *autoSeenBook {
	b := &autoSeenBook{path: path, entries: map[string]autoObservation{}, prev: now, storageOK: true, epochOK: true}
	if path == "" {
		return b
	} // test-only in-memory book
	b.epoch, b.epochOK = readManualEpoch(path)
	if f, e := os.Open(path); e == nil {
		raw, e := io.ReadAll(io.LimitReader(f, autoSeenMaxBytes+1))
		f.Close()
		var s autoSeenState
		if e == nil && len(raw) <= autoSeenMaxBytes && json.Unmarshal(raw, &s) == nil && s.Schema == 2 && b.epochOK && s.Epoch == b.epoch && s.Clean && s.Saved > 0 && now.Unix() >= s.Saved && now.Unix()-s.Saved <= int64(48*time.Hour/time.Second) && len(s.Entries) <= autoMaxSeen {
			// All-or-nothing receipt. Corrupt/future/malformed state starts a new window.
			ok := true
			for d, v := range s.Entries {
				if !autoHost(d) || !safeGroup(v.Group) || v.Seen <= 0 || v.Seen > s.Saved {
					ok = false
					break
				}
			}
			if ok {
				b.entries = s.Entries
				if b.entries == nil {
					b.entries = map[string]autoObservation{}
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
				v := b.entries[d]
				v.Seen = now.Unix()
				b.entries[d] = v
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
	b.refreshEpoch()
	// Inventory confirms existing receipts, never grants ownership to a manually
	// created or legacy entry. An observed move/replacement loses the receipt.
	next := make(map[string]autoObservation)
	for _, g := range m {
		if !usableAuto(g, base, tun) {
			continue
		}
		for _, d := range g.Includes {
			v, ok := b.entries[d]
			if ok && v.Group == g.ID && v.Seen > 0 && v.Seen <= now.Unix() {
				next[d] = v
			}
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
		if v, ok := b.entries[k]; ok && now.Unix() > v.Seen {
			v.Seen = now.Unix()
			b.entries[k] = v
		}
		i := strings.IndexByte(k, '.')
		if i < 0 {
			break
		}
		k = k[i+1:]
	}
}
func (b *autoSeenBook) stale(d string, now time.Time, group ...string) bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.clock(now)
	v, ok := b.entries[d]
	return b.storageOK && b.epochOK && !b.captureFailed && b.observing && ok && (len(group) == 0 || v.Group == group[0]) && v.Seen > 0 && now.Year() >= 2020 && time.Unix(v.Seen, 0).AddDate(0, 0, 30).Before(now)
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
	b.refreshEpoch()
	entries := make(map[string]autoObservation, len(b.entries))
	for k, v := range b.entries {
		entries[k] = v
	}
	s := autoSeenState{Schema: 2, Saved: now.Unix(), Clean: clean && !b.captureFailed && b.epochOK, Epoch: b.epoch, Entries: entries}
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

// The manual CLI and worker share domains.lock. Rotate a durable epoch before
// explicit CLI mutations of reserved Auto groups, so even a remove/re-add between native reads
// cannot inherit stale automatic ownership. Missing marker means no CLI edits.
func readManualEpoch(path string) (string, bool) {
	p := path + ".manual-epoch"
	st, e := os.Lstat(p)
	if errors.Is(e, os.ErrNotExist) {
		return "", true
	}
	if e != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Size() != 32 {
		return "", false
	}
	raw, e := os.ReadFile(p)
	if e != nil || len(raw) != 32 {
		return "", false
	}
	if _, e = hex.DecodeString(string(raw)); e != nil {
		return "", false
	}
	return string(raw), true
}
func rotateManualEpoch(path string) error {
	var nonce [16]byte
	if _, e := rand.Read(nonce[:]); e != nil {
		return e
	}
	dir := filepath.Dir(path)
	f, e := os.CreateTemp(dir, ".auto-manual-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, e = f.WriteString(hex.EncodeToString(nonce[:]))
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e == nil {
		e = ce
	}
	if e == nil {
		e = os.Rename(f.Name(), path+".manual-epoch")
	}
	if e == nil {
		var d *os.File
		d, e = os.Open(dir)
		if e == nil {
			e = d.Sync()
			d.Close()
		}
	}
	return e
}

// Caller holds b.mu.
func (b *autoSeenBook) refreshEpoch() {
	if b.path == "" {
		return
	}
	epoch, ok := readManualEpoch(b.path)
	if !ok || !b.epochOK || epoch != b.epoch {
		clear(b.entries)
	}
	b.epoch, b.epochOK = epoch, ok
}
func (b *autoSeenBook) record(g, d string, now time.Time) {
	if b == nil || !safeGroup(g) || !autoHost(d) {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.clock(now)
	if b.epochOK && len(b.entries) < autoMaxSeen {
		b.entries[d] = autoObservation{Group: g, Seen: now.Unix()}
	}
}

func (b *autoSeenBook) forget(d string) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.entries, d)
}
