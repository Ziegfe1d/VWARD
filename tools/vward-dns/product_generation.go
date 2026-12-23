package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/dnsfilter"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filtermeter"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filterpack"
	"golang.org/x/sys/unix"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
)

type filterPolicyState struct {
	shared     *dnsfilter.Policy
	manual     *dnsfilter.Policy
	packed     *filterpack.Packed
	generation string
	revision   string
	devices    map[filtermeter.ID]*dnsfilter.Policy
}
type filterRuntime struct {
	now             atomic.Pointer[filterPolicyState]
	componentMarker string
	componentOff    atomic.Bool
	store           string
	inventoryDigest string
}

func (f *filterRuntime) policy() *dnsfilter.Policy { return f.policyFor(0) }
func (f *filterRuntime) policyFor(id filtermeter.ID) *dnsfilter.Policy {
	if f.componentOff.Load() {
		return nil
	}
	s := f.now.Load()
	if s == nil {
		return nil
	}
	if id != 0 && s.devices[id] != nil {
		return s.devices[id]
	}
	return s.shared
}
func (f *filterRuntime) refreshComponentGate() {
	f.componentOff.Store(!nativeComponentAllowed(f.componentMarker))
}
func (f *filterRuntime) setManual(p *dnsfilter.Policy) {
	f.now.Store(&filterPolicyState{shared: p, manual: p})
}
func (f *filterRuntime) setPackedBase(p *filterpack.Packed, manual *dnsfilter.Policy, gen string) {
	f.now.Store(&filterPolicyState{shared: manual.WithExternal(p.Shared()), manual: manual, packed: p, generation: gen})
}
func (f *filterRuntime) setPacked(p *filterpack.Packed, manual *dnsfilter.Policy, gen string) {
	f.setPackedBase(p, manual, gen)
	f.refreshDeviceBindings()
}

// Binding updates rebuild only tiny policy wrappers. The same verified Packed
// storage and immutable manual exception maps are shared. Revocation, stale
// generation or stale inventory clears the vendor map, never the base policy.
func (f *filterRuntime) refreshDeviceBindings() {
	old := f.now.Load()
	if old == nil || old.packed == nil || !digestOK(old.generation) || !digestOK(f.inventoryDigest) || f.store == "" {
		return
	}
	e := filterpack.WithEligibleDeviceProfiles(f.store, old.generation, f.inventoryDigest, func(prof filterpack.DeviceProfiles) {
		if old.revision == prof.Revision {
			return
		}
		next := *old
		next.devices = map[filtermeter.ID]*dnsfilter.Policy{}
		next.revision = prof.Revision
		byVendor := map[string]*dnsfilter.Policy{}
		for id, vendor := range prof.Bindings {
			if id == 0 {
				continue
			}
			p := byVendor[vendor]
			if p == nil {
				sel, ok := old.packed.Vendor(vendor)
				if !ok {
					continue
				}
				p = old.manual.WithExternal(sel)
				byVendor[vendor] = p
			}
			next.devices[filtermeter.ID(id)] = p
		}
		f.now.CompareAndSwap(old, &next)
	})
	if e != nil && (len(old.devices) > 0 || old.revision != "") {
		next := *old
		next.devices = nil
		next.revision = ""
		f.now.CompareAndSwap(old, &next)
	}
}
func (f *filterRuntime) reload(dir string, b filterpack.Budget, manual *dnsfilter.Policy) error {
	p, _, e := filterpack.Load(dir, b)
	if e != nil {
		return e
	}
	f.setPacked(p, manual, "")
	return nil
}

// reloadPinned swaps only after verifying the exact selected generation, including on SIGHUP.
func (f *filterRuntime) reloadPinned(dir string, b filterpack.Budget, manual *dnsfilter.Policy, digest string) error {
	p, e := filterpack.LoadPinned(dir, b, digest)
	if e != nil {
		return e
	}
	f.setPacked(p, manual, digest)
	return nil
}
func (f *filterRuntime) reloadConfigured(dir string, b filterpack.Budget, manual *dnsfilter.Policy, digest string) error {
	if digest == "" {
		return f.reload(dir, b, manual)
	}
	return f.reloadPinned(dir, b, manual, digest)
}
func localFilterBudget(dir string, capMiB int) (filterpack.Budget, error) {
	b := filterpack.Budget{}
	m, e := os.ReadFile("/proc/meminfo")
	if e != nil {
		return b, e
	}
	for _, s := range strings.Split(string(m), "\n") {
		w := strings.Fields(s)
		if len(w) != 3 || w[2] != "kB" {
			continue
		}
		n, e := strconv.ParseUint(w[1], 10, 52)
		if e != nil {
			continue
		}
		switch w[0] {
		case "MemTotal:":
			b.RAMMiB = int(min(n/1024, 65536))
		case "MemAvailable:":
			b.Available = n * 1024
		}
	}
	if capMiB != 0 {
		if capMiB < 96 || capMiB > 65536 {
			return b, errors.New("invalid filter memory tier")
		}
		b.RAMMiB = min(b.RAMMiB, capMiB)
		b.Available = min(b.Available, uint64(b.RAMMiB)<<20)
	}
	var st unix.Statfs_t
	if e = unix.Statfs(dir, &st); e != nil {
		return b, e
	}
	if st.Bsize <= 0 || b.Available == 0 || b.RAMMiB == 0 {
		return b, errors.New("unverified filter resource budget")
	}
	b.FreeDisk = uint64(st.Bavail) * uint64(st.Bsize)
	return b, nil
}

type generationSource struct {
	filterpack.Spec
	File string `json:"file"`
}
type generationRequest struct {
	Expected string             `json:"expected"`
	RAMMiB   int                `json:"ram_mib"`
	Sources  []generationSource `json:"sources"`
}

func uniqueTokens(d *json.Decoder, depth int) bool {
	if depth > 5 {
		return false
	}
	t, e := d.Token()
	if e != nil {
		return false
	}
	z, ok := t.(json.Delim)
	if !ok {
		return true
	}
	if z != '{' && z != '[' {
		return false
	}
	seen := map[string]bool{}
	for d.More() {
		if z == '{' {
			key, e := d.Token()
			k, ok := key.(string)
			if e != nil || !ok || seen[k] || k != strings.ToLower(k) {
				return false
			}
			seen[k] = true
		}
		if !uniqueTokens(d, depth+1) {
			return false
		}
	}
	end, e := d.Token()
	return e == nil && (z == '{' && end == json.Delim('}') || z == '[' && end == json.Delim(']'))
}
func prepareGeneration(args []string) error {
	fs := flag.NewFlagSet("filter-generation-prepare", flag.ContinueOnError)
	req := fs.String("request", "", "explicit private staged manifest")
	store := fs.String("store", "", "explicit private filter-only store")
	if e := fs.Parse(args); e != nil {
		return e
	}
	if fs.NArg() != 0 || *req == "" || *store == "" || !filepath.IsAbs(*req) || filepath.Clean(*req) != *req {
		return errors.New("private request and store required")
	}
	dir, name := filepath.Split(*req)
	dir = filepath.Clean(dir)
	f, n, e := filterpack.PrivateInput(dir, name, 16384)
	if e != nil {
		return e
	}
	raw, e := io.ReadAll(io.LimitReader(f, 16385))
	f.Close()
	if e != nil || len(raw) != n {
		return errors.New("invalid manifest snapshot")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if !uniqueTokens(d, 0) || d.Decode(new(any)) != io.EOF {
		return errors.New("ambiguous request")
	}
	var q generationRequest
	d = json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&q) != nil || len(q.Sources) < 1 || len(q.Sources) > 16 {
		return errors.New("invalid manifest")
	}
	b, e := localFilterBudget(*store, q.RAMMiB)
	if e != nil {
		return e
	}
	feeds := make([]filterpack.Feed, 0, len(q.Sources))
	used := map[string]bool{}
	for _, s := range q.Sources {
		if s.File == name || used[s.File] || s.Bytes <= 0 || s.Bytes > 40<<20 {
			return errors.New("invalid source reference")
		}
		used[s.File] = true
		f, n, e := filterpack.PrivateInput(dir, s.File, s.Bytes)
		if e != nil {
			return e
		}
		defer f.Close()
		if s.Bytes != n {
			return errors.New("source size differs")
		}
		feeds = append(feeds, filterpack.Feed{Spec: s.Spec, Read: f})
	}
	raw, e = filterpack.Build(feeds, b)
	if e != nil {
		return e
	}
	h, e := filterpack.Publish(*store, q.Expected, raw, b)
	if e != nil {
		return e
	}
	fmt.Printf("generation=%s bytes=%d router_changes=0\n", h, len(raw))
	return nil
}
