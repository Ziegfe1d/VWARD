package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func vpnOwnershipV2ForTest(raw string, g, c bool) (vpnOwnership, error) {
	p, e := vpnV2Inventory(raw)
	return vpnOwnership{Schema: 2, Hash: p.TunHash, AutoHash: p.AutoHash, RouteHash: p.RouteHash}, e
}
func TestV2ListRetirementPreservesRUAndForeign(t *testing.T) {
	o, e := vpnOwnershipV2ForTest(freshOwnedVPN, true, true)
	if e != nil {
		t.Fatal(e)
	}
	ru := "object-group fqdn RU_Segment\n include ru\n include xn--p1ai\n include added.ru\n!"
	raw := strings.Replace(freshOwnedVPN, "object-group fqdn RU_Segment\n include ru\n include xn--p1ai\n!", ru, 1)
	raw += "object-group fqdn UserList\n include user.example\n!\n"
	cmds, after, e := vpnRemovalPlan(raw, o)
	if e != nil || !strings.Contains(after, ru) || !strings.Contains(after, "route object-group RU_Segment ISP auto") || !strings.Contains(after, "UserList") || strings.Contains(after, "Auto_Domains") || strings.Contains(after, "OpkgTun0") {
		t.Fatal(cmds, after, e)
	}
	for _, variant := range []string{
		strings.Replace(raw, "object-group fqdn Auto_Domains\n!", "object-group fqdn Auto_Domains\n include manual.example\n!", 1),
		raw + "ip policy Other\n dns-proxy route object-group Auto_Domains Wireguard0 auto\n!\n",
		strings.Replace(raw, "route object-group Auto_Domains OpkgTun0 auto", "route object-group Auto_Domains Wireguard0 auto", 1),
	} {
		cmds, after, e = vpnRemovalPlan(variant, o)
		if e != nil || !strings.Contains(after, "object-group fqdn Auto_Domains") || strings.Contains(after, "OpkgTun0") || strings.Contains(strings.Join(cmds, "\n"), "no object-group fqdn Auto_Domains") {
			t.Fatal(cmds, after, e)
		}
	}
	if _, _, e = vpnRemovalPlan(raw+"ip route 10.1.0.0/16 OpkgTun0\n!\n", o); e == nil {
		t.Fatal("foreign tunnel reference accepted")
	}
}

func TestV2AutoRetirementAfterCleanAutomaticAddition(t *testing.T) {
	now := time.Now()
	path := filepath.Join(t.TempDir(), "auto-seen.json")
	o, e := vpnOwnershipV2ForTest(freshOwnedVPN, true, true)
	if e != nil {
		t.Fatal(e)
	}
	raw := strings.Replace(freshOwnedVPN, "object-group fqdn Auto_Domains\n!", "object-group fqdn Auto_Domains\n include learned.example\n!", 1)
	book := newAutoSeenBook(path, now)
	f := autoFixture()
	dest, e := applyAutoDomain(context.Background(), f.command, "Auto_Domains", "OpkgTun0", "learned.example", book, now, func() bool { return true })
	if e != nil || dest != "Auto_Domains" || !hasEntry(f, "Auto_Domains", "learned.example") {
		t.Fatal(dest, e, f.commands)
	}
	book.flush(now, true, true)
	o.AutoMembers = retirementAutoMembers(path, now)
	_, after, e := vpnRemovalPlan(raw, o)
	if e != nil || strings.Contains(after, "Auto_Domains") {
		t.Fatal(after, e)
	}
	for _, changed := range []string{raw + "ip policy Other\n dns-proxy route object-group Auto_Domains Wireguard0 auto\n!\n", strings.Replace(raw, "include learned.example", "include learned.example\n include manual.example", 1), strings.Replace(raw, "include learned.example", "description Changed\n include learned.example", 1)} {
		_, after, e = vpnRemovalPlan(changed, o)
		if e != nil || !strings.Contains(after, "Auto_Domains") {
			t.Fatal(after, e)
		}
	}
	if e = rotateManualEpoch(path); e != nil {
		t.Fatal(e)
	}
	o.AutoMembers = retirementAutoMembers(path, now)
	if o.AutoMembers != nil {
		t.Fatal("manual epoch should invalidate ownership")
	}
	_, after, e = vpnRemovalPlan(raw, o)
	if e != nil || !strings.Contains(after, "Auto_Domains") {
		t.Fatal(after, e)
	}
	// Unclean checkpoint cannot authorize deletion.
	b, _ := json.Marshal(autoSeenState{Schema: 2, Saved: now.Unix(), Clean: false, Entries: map[string]autoObservation{"learned.example": {Group: "Auto_Domains", Seen: now.Unix()}}})
	if e = os.WriteFile(path, b, 0600); e != nil {
		t.Fatal(e)
	}
	if retirementAutoMembers(path, now) != nil {
		t.Fatal("unclean receipt accepted")
	}
}
