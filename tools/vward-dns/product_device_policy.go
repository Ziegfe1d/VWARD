package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filterpack"
	"net/netip"
	"os"
	"time"
)

// Operator-only explicit persisted intent. The current recommendation view is
// deliberately aggregated and cannot supply a proven UID, so it must not turn a
// manufacturer's suggestion into an assignment. A UID/address/MAC may only
// originate in the exact private admitted transport inventory. No native writes.
func deviceProfileCLI(args []string) error {
	if len(args) == 0 {
		return errors.New("filter-device-profile show|set")
	}
	f := flag.NewFlagSet("filter-device-profile "+args[0], flag.ContinueOnError)
	store := f.String("store", "", "private filter store")
	expected := f.String("expected", "", "profile revision or none")
	consent := f.String("consent", "", "approved filter consent revision")
	gen := f.String("generation", "", "approved filter generation")
	inventory := f.String("inventory", "", "private direct client inventory")
	address := f.String("address", "", "admitted LAN listener address")
	id := f.Uint("uid", 0, "opaque verified inventory ID")
	vendor := f.String("vendor", "", "explicit native.* profile, or none to clear")
	if e := f.Parse(args[1:]); e != nil {
		return e
	}
	if f.NArg() != 0 || *store == "" {
		return errors.New("private filter store required")
	}
	if args[0] == "show" {
		if *expected != "" || *consent != "" || *gen != "" || *inventory != "" || *address != "" || *id != 0 || *vendor != "" {
			return errors.New("show accepts store only")
		}
		v, e := filterpack.ReadDeviceProfiles(*store)
		if e != nil {
			return e
		}
		return json.NewEncoder(os.Stdout).Encode(v)
	}
	if args[0] != "set" || *id == 0 || uint64(*id) > 0xffffffff || *expected == "" || *vendor == "" || !digestOK(*consent) || !digestOK(*gen) {
		return errors.New("explicit UID, vendor, generation and CAS revisions required")
	}
	a, e := netip.ParseAddr(*address)
	if e != nil {
		return errors.New("admitted local LAN address required")
	}
	raw, e := readDirectFile(*inventory)
	if e != nil {
		return e
	}
	var input directInventoryFile
	if json.Unmarshal(raw, &input) != nil {
		return errors.New("direct inventory unavailable")
	}
	prefix, e := directLocalPrefix(input.Interface, a)
	if e != nil {
		return e
	}
	d, e := parseDirectInventory(raw, prefix, a, time.Now())
	if e != nil {
		return e
	}
	found := false
	for _, p := range d.clients {
		if uint32(p.id) == uint32(*id) {
			found = true
			break
		}
	}
	if !found {
		return errors.New("UID not present in the explicit direct inventory")
	}
	budget, e := localFilterBudget(*store, 0)
	if e != nil {
		return e
	}
	profile, e := filterpack.SetDeviceProfile(*store, *expected, *consent, *gen, fmt.Sprintf("%x", d.hash), uint32(*id), *vendor, budget)
	if e != nil {
		return e
	}
	return json.NewEncoder(os.Stdout).Encode(profile)
}
