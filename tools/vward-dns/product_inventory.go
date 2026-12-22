package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filterpack"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filterprofile"
)

const inventoryLimit = 256 << 10
const annotationLimit = 32 << 10

var errInventory = errors.New("invalid or unverified inventory")

type inventoryRecommendation struct {
	Source       string `json:"source"`
	Manufacturer string `json:"manufacturer"`
	Devices      int    `json:"devices"`
	Coverage     string `json:"coverage"`
	Evidence     string `json:"evidence"`
	Activation   string `json:"activation"`
}
type inventoryResult struct {
	Identity           string                    `json:"identity"`
	InventoryAvailable bool                      `json:"inventory_available"`
	RAMMiB             int                       `json:"ram_mib"`
	Base               string                    `json:"base"`
	BaseMode           string                    `json:"base_mode"`
	OnlineDevices      int                       `json:"online_devices"`
	UnknownDevices     int                       `json:"unknown_devices"`
	Recommendations    []inventoryRecommendation `json:"recommendations"`
}
type inventoryHost struct {
	MAC        string `json:"mac"`
	IP         string `json:"ip"`
	Active     bool   `json:"active"`
	Registered bool   `json:"registered"`
}
type inventoryAnnotation struct {
	MAC      string `json:"mac"`
	Vendor   string `json:"vendor"`
	Disabled bool   `json:"disabled"`
}
type inventoryOwner struct {
	Manual  string                `json:"manual_base"`
	Devices []inventoryAnnotation `json:"devices"`
}

// Duplicate/case-conflicting JSON keys never become identity evidence. Unknown
// hotspot metadata is ignored, but depth/size and complete decoding are checked.
func inventoryTokens(d *json.Decoder, depth int) bool {
	if depth > 20 {
		return false
	}
	tok, e := d.Token()
	if e != nil {
		return false
	}
	z, ok := tok.(json.Delim)
	if !ok {
		return true
	}
	if z != '{' && z != '[' {
		return false
	}
	seen := map[string]bool{}
	for d.More() {
		if z == '{' {
			k, e := d.Token()
			key, ok := k.(string)
			if e != nil || !ok {
				return false
			}
			key = strings.ToLower(key)
			if seen[key] {
				return false
			}
			seen[key] = true
		}
		if !inventoryTokens(d, depth+1) {
			return false
		}
	}
	end, e := d.Token()
	return e == nil && (z == '{' && end == json.Delim('}') || z == '[' && end == json.Delim(']'))
}
func inventoryRead(r io.Reader, max int) ([]byte, error) {
	raw, e := io.ReadAll(io.LimitReader(r, int64(max)+1))
	if e != nil || len(raw) > max {
		return nil, errInventory
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if !inventoryTokens(d, 0) || d.Decode(new(any)) != io.EOF {
		return nil, errInventory
	}
	return raw, nil
}
func inventoryHosts(r io.Reader) ([]inventoryHost, error) {
	raw, e := inventoryRead(r, inventoryLimit)
	if e != nil {
		return nil, e
	}
	var envelope map[string]json.RawMessage
	if json.Unmarshal(raw, &envelope) != nil {
		return nil, errInventory
	}
	if envelope["host"] != nil && envelope["hosts"] != nil {
		return nil, errInventory
	}
	rows := envelope["host"]
	if rows == nil {
		rows = envelope["hosts"]
	}
	rows = bytes.TrimSpace(rows)
	if len(rows) == 0 {
		return nil, errInventory
	}
	var hs []inventoryHost
	switch rows[0] {
	case '[':
		if json.Unmarshal(rows, &hs) != nil {
			return nil, errInventory
		}
	case '{':
		var m map[string]inventoryHost
		if json.Unmarshal(rows, &m) != nil {
			return nil, errInventory
		}
		for _, h := range m {
			hs = append(hs, h)
		}
	default:
		return nil, errInventory
	}
	if len(hs) > 1024 {
		return nil, errInventory
	}
	return hs, nil
}
func inventoryMAC(raw string) (id string, stable bool) {
	m, e := net.ParseMAC(raw)
	if e != nil || len(m) != 6 || len(raw) != 17 || m[0]&1 != 0 || m.String() == "00:00:00:00:00:00" {
		return "", false
	}
	return m.String(), m[0]&2 == 0
}
func ownerAnnotations(path string) (inventoryOwner, error) {
	o := inventoryOwner{}
	if path == "" {
		return o, nil
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return o, errInventory
	}
	dir, name := filepath.Split(path)
	f, n, e := filterpack.PrivateInput(filepath.Clean(dir), name, annotationLimit)
	if errors.Is(e, os.ErrNotExist) {
		return o, nil
	}
	if e != nil {
		return o, errInventory
	}
	defer f.Close()
	raw, e := inventoryRead(f, annotationLimit)
	if e != nil || len(raw) != n {
		return o, errInventory
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if string(bytes.TrimSpace(raw)) == "null" || d.Decode(&o) != nil || len(o.Devices) > 512 {
		return o, errInventory
	}
	if o.Manual != "" {
		_, ok := filterpack.Provenance(o.Manual)
		if !(ok && !strings.HasPrefix(o.Manual, "native.")) && o.Manual != "oisd-small" && o.Manual != "oisd-big" && o.Manual != "disabled" {
			return o, errInventory
		}
	}
	seen := map[string]bool{}
	for i, row := range o.Devices {
		id, _ := inventoryMAC(row.MAC)
		if id == "" || seen[id] || len(row.Vendor) > 48 {
			return o, errInventory
		}
		seen[id] = true
		o.Devices[i].MAC = id
	}
	return o, nil
}
func inventoryBase(ram int) string {
	// Nominal hardware has reserved memory absent from MemTotal. Use exactly
	// the same thresholds as compact-pack admission; still only a shortlist.
	switch {
	case ram < 96:
		return ""
	case ram < 240:
		return "peter-lowe"
	case ram < 480:
		return "hagezi-light"
	case ram < 960:
		return "hagezi-normal"
	default:
		return "hagezi-pro"
	}
}
func inventoryPlan(r io.Reader, annotation, store string, ram int) (inventoryResult, error) {
	res := inventoryResult{Identity: "unverified", RAMMiB: ram, Base: inventoryBase(ram), BaseMode: "recommendation", Recommendations: []inventoryRecommendation{}}
	if res.Base == "" {
		res.BaseMode = "unavailable"
	}
	hs, e := inventoryHosts(r)
	if e != nil {
		return res, e
	}
	owner, e := ownerAnnotations(annotation)
	if e != nil {
		return res, e
	}
	res.InventoryAvailable = true
	if owner.Manual != "" {
		res.Base = owner.Manual
		res.BaseMode = "manual"
	}
	// Hostnames, OUI, arbitrary vendor/manufacturer fields from unverified RCI
	// schemas and randomized MAC never qualify. Owner tags are suggestions only.
	byID := map[string]inventoryHost{}
	ids := map[string]int{}
	ips := map[netip.Addr]int{}
	for _, h := range hs {
		id, _ := inventoryMAC(h.MAC)
		if id == "" {
			continue
		}
		ids[id]++
		if !h.Active {
			continue
		}
		byID[id] = h
		if ip, err := netip.ParseAddr(h.IP); err == nil {
			ips[ip.Unmap()]++
		}
	}
	res.OnlineDevices = len(byID)
	res.UnknownDevices = res.OnlineDevices
	groups := map[string]inventoryRecommendation{}
	var pack *filterpack.Packed
	if store != "" && filepath.IsAbs(store) && filepath.Clean(store) == store && res.Base != "" && res.Base != "disabled" {
		if b, er := localFilterBudget(store, ram); er == nil {
			if p, which, er := filterpack.Load(store, b); er == nil && which == "current" {
				pack = p
			}
		}
	}
	for _, tag := range owner.Devices {
		h, ok := byID[tag.MAC]
		_, stable := inventoryMAC(tag.MAC)
		ip, ep := netip.ParseAddr(h.IP)
		if strings.TrimSpace(tag.Vendor) == "" || !ok || !stable || ids[tag.MAC] != 1 || !h.Registered || ep != nil || !ip.IsGlobalUnicast() || ip.Zone() != "" || ips[ip.Unmap()] != 1 {
			continue
		}
		res.UnknownDevices--
		if ram < 96 || res.Base == "" || res.Base == "disabled" {
			continue
		}
		source := filterprofile.VendorSuggestion(tag.Vendor, true, tag.Disabled, false)
		if source == "" {
			continue
		}
		coverage := "unverified"
		if pack != nil {
			if n, ok := pack.UncoveredVendor(res.Base, source); ok {
				if n == 0 {
					continue
				}
				coverage = "additional_rules_verified"
			}
		}
		label := strings.TrimPrefix(source, "native.")
		switch label {
		case "oppo-realme":
			label = "OPPO / Realme"
		case "webos":
			label = "LG webOS"
		default:
			label = strings.ToUpper(label[:1]) + label[1:]
		}
		v := groups[source]
		v = inventoryRecommendation{Source: source, Manufacturer: label, Devices: v.Devices + 1, Coverage: coverage, Evidence: "owner_annotation", Activation: "requires_client_proof"}
		groups[source] = v
	}
	for _, v := range groups {
		res.Recommendations = append(res.Recommendations, v)
	}
	sort.Slice(res.Recommendations, func(i, j int) bool { return res.Recommendations[i].Source < res.Recommendations[j].Source })
	return res, nil
}
func reviewFilterInventory(args []string, r io.Reader, w io.Writer) error {
	fs := flag.NewFlagSet("filter-inventory-plan", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	annotation := fs.String("annotations", "", "private owner annotation file")
	store := fs.String("store", "", "optional explicit packed snapshot coverage review")
	ceiling := fs.Int("ram-mib", 0, "lower memory ceiling")
	if fs.Parse(args) != nil || fs.NArg() != 0 || *ceiling < 0 || *ceiling > 65536 {
		return errInventory
	}
	ram := 0
	b, e := os.ReadFile("/proc/meminfo")
	if e == nil {
		for _, l := range strings.Split(string(b), "\n") {
			f := strings.Fields(l)
			if len(f) == 3 && f[0] == "MemTotal:" && f[2] == "kB" {
				n, er := strconv.ParseUint(f[1], 10, 52)
				if er == nil {
					ram = int(min(n/1024, 65536))
				}
				break
			}
		}
	}
	if *ceiling != 0 && ram > *ceiling {
		ram = *ceiling
	}
	result, e := inventoryPlan(r, *annotation, *store, ram)
	if e != nil {
		return e
	}
	return json.NewEncoder(w).Encode(result)
}
