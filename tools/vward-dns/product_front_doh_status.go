package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filtercmd"
)

const frontDohReportName = "doh-observation"

type frontDoHReceipt struct {
	PID         int               `json:"pid"`
	Start       string            `json:"start"`
	Owner       frontOwner        `json:"owner"`
	Selection   string            `json:"selection"`
	NativeSHA   string            `json:"native_sha"`
	SourceStamp string            `json:"source_stamp"`
	Checked     int64             `json:"checked"`
	Until       int64             `json:"until"`
	Device      string            `json:"device"`
	Index       int               `json:"index"`
	VPN         bool              `json:"vpn"`
	States      map[string]string `json:"states"`
	ScopeExits  map[string]string `json:"scope_exits,omitempty"`
	VPNDevice   string            `json:"vpn_device,omitempty"`
	VPNIndex    int               `json:"vpn_index,omitempty"`
}

func frontDoHInterface(p nativeFrontObservation, vpn bool) (string, int, error) {
	device := p.OrdinaryDevice
	if vpn {
		device = p.VPNDevice
	}
	i, e := net.InterfaceByName(device)
	if e != nil || i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 || (i.Flags&net.FlagPointToPoint != 0) != vpn {
		return "", 0, errors.New("front DNS interface unverified")
	}
	return device, i.Index, nil
}
func frontStampDigest(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
func clearFrontDoHReport()             { _ = os.Remove(filepath.Join(frontRuntimeDir, frontDohReportName)) }
func buildFrontDoHReport(d *frontDispatch, o frontOwner, stamp, device string, index int, now time.Time) (frontDoHReceipt, bool) {
	var r frontDoHReceipt
	if d == nil || d.plan == nil || d.fallback == nil || !digestOK(d.selection) || !digestOK(d.native.ConfigSHA) || d.nativeChecked.IsZero() || d.nativeChecked.After(now) || now.Sub(d.nativeChecked) >= 60*time.Second || !d.expires.After(now) {
		return r, false
	}
	start, e := processIdentityCurrent()
	if e != nil {
		return r, false
	}
	until := d.nativeChecked.Add(60 * time.Second)
	if d.expires.Before(until) {
		until = d.expires
	}
	states := map[string]string{}
	for id, v := range d.fallback.observed {
		if v.until.After(now) {
			states[id] = v.state
			if v.until.Before(until) {
				until = v.until
			}
		}
	}
	if len(states) == 0 || until.Unix() <= now.Unix() {
		return r, false
	}
	r = frontDoHReceipt{PID: os.Getpid(), Start: start, Owner: o, Selection: d.selection, NativeSHA: d.native.ConfigSHA, SourceStamp: frontStampDigest(stamp), Checked: d.nativeChecked.Unix(), Until: until.Unix(), Device: device, Index: index, VPN: d.dohViaVPN, States: states}
	if d.mixedRoutes != nil {
		r.ScopeExits = map[string]string{}
		r.VPNDevice = d.mixedVPNDevice
		r.VPNIndex = d.mixedVPNIndex
		for id := range states {
			v, ok := d.mixedRoutes[id]
			if !ok {
				return frontDoHReceipt{}, false
			}
			if v {
				r.ScopeExits[id] = "vpn"
			} else {
				r.ScopeExits[id] = "isp"
			}
		}
	}
	return r, true
}
func writeFrontDoHReport(d *frontDispatch, o frontOwner, stamp, device string, index int) {
	r, ok := buildFrontDoHReport(d, o, stamp, device, index, time.Now())
	if !ok {
		clearFrontDoHReport()
		return
	}
	b, e := json.Marshal(r)
	if e != nil || len(b) > 8192 {
		clearFrontDoHReport()
		return
	}
	if e = frontAtomic(frontRuntimeDir, frontDohReportName, b); e != nil {
		clearFrontDoHReport()
	}
}

// Pure check of the short-lived owner-private status. The production caller
// also independently rechecks real process identity and current interface.
func validateFrontDoHReport(r frontDoHReceipt, o frontOwner, selection, stamp string, now int64) bool {
	if r.Owner != o || r.Selection != selection || !digestOK(r.Selection) || !digestOK(r.NativeSHA) || r.SourceStamp != frontStampDigest(stamp) || r.Checked > now || r.Checked+60 <= now || r.Until <= now || r.Until > r.Checked+60 || r.PID <= 0 || r.Start == "" || r.Device == "" || r.Index <= 0 || len(r.States) == 0 || len(r.States) > 64 {
		return false
	}
	mixed := len(r.ScopeExits) > 0
	if mixed {
		if r.VPN || r.VPNDevice == "" || r.VPNDevice == r.Device || r.VPNIndex <= 0 || r.VPNIndex == r.Index || len(r.ScopeExits) != len(r.States) {
			return false
		}
	} else if r.VPNDevice != "" || r.VPNIndex != 0 {
		return false
	}
	for id, state := range r.States {
		vpn := r.VPN
		if mixed {
			exit := r.ScopeExits[id]
			if exit != "isp" && exit != "vpn" {
				return false
			}
			vpn = exit == "vpn"
		}
		if id == "" || !(state == "doh" || state == "wait" || state == "cross_exit_hold" || state == "auto_origin_hold" || vpn && state == "vpn_dns" || !vpn && state == "provider_dns") {
			return false
		}
	}
	return true
}
func frontDoHStatus(args []string) error {
	if len(args) != 0 {
		return errors.New("unexpected arguments")
	}
	unknown := func() error {
		fmt.Println(`{"observed":false,"scope":"existing_bound_front_dns_only","native_route_changed":false}`)
		return nil
	}
	raw, e := readGlobalFile(filepath.Join(frontRuntimeDir, frontDohReportName), 8192)
	if e != nil {
		return unknown()
	}
	var r frontDoHReceipt
	dec := json.NewDecoder(bytes.NewReader(raw))
	if !uniqueTokens(dec, 0) || dec.Decode(new(any)) != io.EOF {
		return unknown()
	}
	dec = json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&r) != nil {
		return unknown()
	}
	o, e := frontReadOwner()
	if e != nil {
		return unknown()
	}
	inv := frontBundled
	if _, e = os.Lstat(frontFetched); e == nil {
		inv = frontFetched
	} else if !os.IsNotExist(e) {
		return unknown()
	}
	stamp := frontInputsStamp(true)
	selection, e := filtercmd.CurrentIntentDigest(frontIntent, frontCatalog, inv)
	if e != nil || !validateFrontDoHReport(r, o, selection, stamp, time.Now().Unix()) {
		return unknown()
	}
	start, e := processIdentity(r.PID)
	if e != nil || start != r.Start || !stockFrontPID(r.PID) {
		return unknown()
	}
	p := nativeFrontObservation{OrdinaryDevice: r.Device, VPNDevice: r.Device}
	_, index, e := frontDoHInterface(p, r.VPN)
	if e != nil || index != r.Index || frontInputsStamp(true) != stamp || r.Until <= time.Now().Unix() {
		return unknown()
	}
	exit := "isp"
	if r.VPN {
		exit = "vpn"
	}
	if len(r.ScopeExits) > 0 {
		_, index, e := frontDoHInterface(nativeFrontObservation{VPNDevice: r.VPNDevice}, true)
		if e != nil || index != r.VPNIndex || frontInputsStamp(true) != stamp || r.Until <= time.Now().Unix() {
			return unknown()
		}
		exit = "mixed"
	}
	return json.NewEncoder(os.Stdout).Encode(struct {
		Observed           bool              `json:"observed"`
		Scope              string            `json:"scope"`
		Exit               string            `json:"scope_exit"`
		NativeRouteChanged bool              `json:"native_route_changed"`
		TTL                int64             `json:"ttl_seconds"`
		States             map[string]string `json:"states"`
		ScopeExits         map[string]string `json:"scope_exits,omitempty"`
	}{true, "existing_bound_front_dns_only", exit, false, r.Until - time.Now().Unix(), r.States, r.ScopeExits})
}
