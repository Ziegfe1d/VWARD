package main

import (
	"encoding/json"
	"errors"
	"flag"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filtermeter"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filterpack"
	"net/netip"
	"os"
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
	inventory6 := f.String("inventory6", "", "optional private IPv6 direct client inventory")
	address6 := f.String("address6", "", "optional admitted IPv6 LAN listener address")
	allLAN := f.Bool("direct-lan-all", false, "match explicit all-LAN listener scope")
	id := f.Uint("uid", 0, "opaque verified inventory ID")
	vendor := f.String("vendor", "", "explicit native.* profile, or none to clear")
	if e := f.Parse(args[1:]); e != nil {
		return e
	}
	if f.NArg() != 0 || *store == "" {
		return errors.New("private filter store required")
	}
	if args[0] == "show" {
		if *expected != "" || *consent != "" || *gen != "" || *inventory != "" || *address != "" || *inventory6 != "" || *address6 != "" || *allLAN || *id != 0 || *vendor != "" {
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
	if (*address6 != "") != (*inventory6 != "") {
		return errors.New("both IPv6 address and inventory required")
	}
	d, e := readPinnedDirectInventoryMode(*inventory, a, *allLAN)
	if e != nil {
		return e
	}
	var d6 *directInventory
	if *address6 != "" {
		a6, e := netip.ParseAddr(*address6)
		if e != nil || !a6.Is6() || !directLANAddress(a6) {
			return errors.New("admitted IPv6 LAN address required")
		}
		d6, e = readPinnedDirectInventoryMode(*inventory6, a6, *allLAN)
		if e != nil {
			return e
		}
	}
	digest := directProfileIdentity(d, d6, *allLAN, filtermeter.ID(*id))
	if digest == "" {
		return errors.New("UID not present in the exact admitted direct inventory")
	}
	budget, e := localFilterBudget(*store, 0)
	if e != nil {
		return e
	}
	profile, e := filterpack.SetDeviceProfile(*store, *expected, *consent, *gen, digest, uint32(*id), *vendor, budget)
	if e != nil {
		return e
	}
	return json.NewEncoder(os.Stdout).Encode(profile)
}
