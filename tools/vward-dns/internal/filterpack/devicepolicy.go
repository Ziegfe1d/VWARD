package filterpack

import (
	"crypto/rand"
	"errors"
	"fmt"
	"golang.org/x/sys/unix"
	"io"
	"sort"
	"strconv"
	"strings"
)

// DeviceProfiles is explicit operator intent, never a firmware/client-path
// receipt. InventoryDigest pins the original transport identity manifest.
// A changed consent revision, generation or inventory clears all eligibility.
type DeviceProfiles struct {
	Revision        string            `json:"revision"`
	Consent         string            `json:"consent"`
	Generation      string            `json:"generation"`
	InventoryDigest string            `json:"inventory_digest"`
	Bindings        map[uint32]string `json:"bindings"`
	State           string            `json:"effective_state"`
}

const deviceProfileFile = "DEVICE-PROFILES"

func emptyProfiles() DeviceProfiles {
	return DeviceProfiles{Revision: "none", Bindings: map[uint32]string{}, State: "pending_client_proof"}
}
func parseDeviceProfiles(raw []byte) (DeviceProfiles, error) {
	p := emptyProfiles()
	if len(raw) > 8192 || !strings.HasSuffix(string(raw), "\n") {
		return p, errInvalid
	}
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	h := strings.Split(lines[0], " ")
	if len(h) != 5 || h[0] != "VWDP1" || !pin(h[1]) || !pin(h[2]) || !pin(h[3]) || !pin(h[4]) || len(lines) > 65 {
		return p, errInvalid
	}
	p.Revision, p.Consent, p.Generation, p.InventoryDigest = h[1], h[2], h[3], h[4]
	var last uint64
	for _, l := range lines[1:] {
		f := strings.Split(l, " ")
		if len(f) != 2 {
			return emptyProfiles(), errInvalid
		}
		id, e := strconv.ParseUint(f[0], 10, 32)
		_, known := Provenance(f[1])
		if e != nil || id == 0 || id <= last || strconv.FormatUint(id, 10) != f[0] || !known || !strings.HasPrefix(f[1], "native.") {
			return emptyProfiles(), errInvalid
		}
		last = id
		p.Bindings[uint32(id)] = f[1]
	}
	return p, nil
}
func readDeviceProfilesFD(d int) (DeviceProfiles, error) {
	f, n, e := regular(d, deviceProfileFile, 8192)
	if errors.Is(e, unix.ENOENT) {
		return emptyProfiles(), nil
	}
	if e != nil {
		return emptyProfiles(), e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, 8193))
	if e != nil || len(b) != n {
		return emptyProfiles(), errInvalid
	}
	return parseDeviceProfiles(b)
}

// Show reports saved intent only. It never publishes MACs, IPs or names.
func ReadDeviceProfiles(dir string) (DeviceProfiles, error) {
	d, e := dirfd(dir)
	if e != nil {
		return emptyProfiles(), e
	}
	defer unix.Close(d)
	if e = unix.Flock(d, unix.LOCK_SH|unix.LOCK_NB); e != nil {
		return emptyProfiles(), e
	}
	return readDeviceProfilesFD(d)
}

// EligibleDeviceProfiles is a cheap read (no full pack compile), valid only
// for a live immutable packed generation already verified by its caller.
// Revalidate stored consent + exact inventory digest on each reload.
func WithEligibleDeviceProfiles(dir, gen, inv string, fn func(DeviceProfiles)) error {
	d, e := dirfd(dir)
	if e != nil {
		return e
	}
	defer unix.Close(d)
	if e = unix.Flock(d, unix.LOCK_SH|unix.LOCK_NB); e != nil {
		return e
	}
	p, e := readDeviceProfilesFD(d)
	if e != nil {
		return e
	}
	v, e := storedIntent(d)
	if e != nil || v.Mode != "on" || v.Requested != gen || p.Generation != gen || p.Consent != v.Revision || p.InventoryDigest != inv || !pin(inv) {
		return errors.New("device profile intent not current")
	}
	pair, e := readPair(d)
	if e != nil || pair.cur != gen {
		return errors.New("device profile generation not current")
	}
	fn(p)
	return nil
}

// SetDeviceProfile is an explicit CAS. No implicit vendor derivation. The
// caller independently verified this opaque ID belongs to the pinned direct
// inventory before entering. Clearing affects only the selected ID.
func SetDeviceProfile(dir, expected, consent, gen, inv string, id uint32, vendor string, b Budget) (DeviceProfiles, error) {
	if expected != "none" && !pin(expected) || !pin(consent) || !pin(gen) || !pin(inv) || id == 0 {
		return emptyProfiles(), errInvalid
	}
	d, e := dirfd(dir)
	if e != nil {
		return emptyProfiles(), e
	}
	defer unix.Close(d)
	if e = unix.Flock(d, unix.LOCK_EX|unix.LOCK_NB); e != nil {
		return emptyProfiles(), e
	}
	old, e := readDeviceProfilesFD(d)
	if e != nil || old.Revision != expected {
		return emptyProfiles(), errors.New("device profile revision changed")
	}
	v, e := storedIntent(d)
	if e != nil || v.Mode != "on" || v.Revision != consent || v.Requested != gen {
		return emptyProfiles(), errors.New("filter consent changed")
	}
	pair, e := readPair(d)
	if e != nil || pair.cur != gen {
		return emptyProfiles(), errors.New("filter generation changed")
	}
	var p *Packed
	if vendor != "none" {
		p, e = fromDisk(d, gen, b)
		if e != nil {
			return emptyProfiles(), e
		}
	}
	if old.Consent != consent || old.Generation != gen || old.InventoryDigest != inv {
		old.Bindings = map[uint32]string{}
	}
	if vendor == "none" {
		delete(old.Bindings, id)
	} else {
		if _, ok := p.Vendor(vendor); !ok {
			return emptyProfiles(), errors.New("vendor not in approved generation")
		}
		old.Bindings[id] = vendor
	}
	if len(old.Bindings) > 64 {
		return emptyProfiles(), errInvalid
	}
	var nonce [32]byte
	if _, e = rand.Read(nonce[:]); e != nil {
		return emptyProfiles(), e
	}
	rev := fmt.Sprintf("%x", nonce)
	var s strings.Builder
	fmt.Fprintf(&s, "VWDP1 %s %s %s %s\n", rev, consent, gen, inv)
	ids := make([]uint32, 0, len(old.Bindings))
	for id := range old.Bindings {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		fmt.Fprintf(&s, "%d %s\n", id, old.Bindings[id])
	}
	tmp, e := writeTemp(d, []byte(s.String()))
	if e != nil {
		return emptyProfiles(), e
	}
	defer unix.Unlinkat(d, tmp, 0)
	if e = unix.Renameat(d, tmp, d, deviceProfileFile); e != nil {
		return emptyProfiles(), e
	}
	if e = unix.Fsync(d); e != nil {
		return emptyProfiles(), errors.New("device profile durability uncertain")
	}
	got, e := readDeviceProfilesFD(d)
	if e != nil || got.Revision != rev {
		return emptyProfiles(), errors.New("device profile readback failed")
	}
	return got, nil
}
