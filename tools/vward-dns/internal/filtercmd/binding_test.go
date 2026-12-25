package filtercmd

import (
	"context"
	"errors"
	"net/netip"
	"testing"
)

func sampleBinding() filterBinding {
	return filterBinding{"trial01.vward-filter.test", netip.MustParseAddrPort("127.0.0.1:65160"), netip.MustParseAddr("198.18.11.27")}
}

type fakeNative struct {
	views           bindingViews
	writes          []bool
	dropReply       bool
	failProof       bool
	preserveForeign bool
}

func (d *fakeNative) observe(context.Context, filterBinding) (bindingViews, error) {
	return d.views, nil
}
func (d *fakeNative) set(_ context.Context, _ filterBinding, on bool) error {
	d.writes = append(d.writes, on)
	if on {
		d.views = bindingViews{running: ownedRule, live: ownedRule}
	} else {
		d.views = bindingViews{}
	}
	if d.dropReply {
		return errors.New("lost reply")
	}
	return nil
}
func (d *fakeNative) prove(_ context.Context, _ filterBinding, firm bool) error {
	if firm && d.failProof {
		if d.preserveForeign {
			d.views.running = foreignRule
		}
		return errors.New("wrong client response")
	}
	return nil
}

type memoryJournal struct{ present bool }

func (j *memoryJournal) remember(filterBinding) error {
	if j.present {
		return errors.New("pending")
	}
	j.present = true
	return nil
}
func (j *memoryJournal) clear() error { j.present = false; return nil }

func TestBindingRollbackAndLostReply(t *testing.T) {
	for _, fail := range []bool{false, true} {
		d, j := &fakeNative{dropReply: true, failProof: fail}, &memoryJournal{}
		err := trialBinding(context.Background(), d, j, sampleBinding())
		if (err != nil) != fail || len(d.writes) != 2 || !d.writes[0] || d.writes[1] ||
			d.views != (bindingViews{}) || j.present {
			t.Fatalf("%#v %#v %v", d, j, err)
		}
	}
}
func TestBindingProtectsForeignAndSavedRules(t *testing.T) {
	for _, v := range []bindingViews{{running: foreignRule}, {live: ownedRule}, {startup: ownedRule}} {
		d, j := &fakeNative{views: v}, &memoryJournal{}
		if err := trialBinding(context.Background(), d, j, sampleBinding()); err == nil || len(d.writes) != 0 || j.present {
			t.Fatalf("did not preserve %#v", v)
		}
	}
	d, j := &fakeNative{failProof: true, preserveForeign: true}, &memoryJournal{}
	if err := trialBinding(context.Background(), d, j, sampleBinding()); err == nil || !j.present || len(d.writes) != 1 || d.views.running != foreignRule {
		t.Fatalf("foreign edit not preserved: %#v %#v %v", d, j, err)
	}
}
func TestNativeBindingSnapshots(t *testing.T) {
	b := sampleBinding()
	header := "interface PPPoE0\n!\n"
	for _, tc := range []struct {
		config string
		state  ruleState
	}{
		{header, missingRule},
		{header + b.rule() + "\n", ownedRule},
		{header + b.rule() + "\n" + b.rule() + "\n", foreignRule},
		{header + " ip name-server 192.0.2.12 vward-filter.test\n", foreignRule},
		{header + " include *.trial01.vward-filter.test\n", foreignRule},
		{header + " https filter domain vward-filter.test\n", foreignRule},
	} {
		got, e := classifyConfiguredScope(tc.config, b)
		if e != nil || got != tc.state {
			t.Fatalf("%q: %v %v", tc.config, got, e)
		}
	}
	for _, tc := range []struct {
		config string
		state  ruleState
	}{
		{"dns_server = 192.0.2.12\n", missingRule},
		{"dns_server = 192.0.2.12\ndns_server = 127.0.0.1:65160 trial01.vward-filter.test\n", ownedRule},
		{"dns_server = 127.0.0.1:53\n", foreignRule},
		{"dns_server = 192.0.2.12\ndns_server = 127.0.0.1:65160 vward-filter.test\n", foreignRule},
	} {
		got, e := liveState(tc.config, b)
		if e != nil || got != tc.state {
			t.Fatalf("%q: %v %v", tc.config, got, e)
		}
	}
	if _, err := classifyConfiguredScope("interface PPPoE0\n", b); err == nil {
		t.Fatal("truncated read accepted")
	}
	b.Domain = "example.com"
	if b.validate() == nil {
		t.Fatal("non-test scope accepted")
	}
}

func TestPartialNativeConfigDoesNotAuthorizePresenceOrAbsence(t *testing.T) {
	b := sampleBinding()
	for _, snapshot := range []string{
		"interface PPPoE0\n!\n",
		"interface PPPoE0\n!\n" + b.rule() + "\n!\n",
	} {
		if result, err := configuredState(snapshot, b); err == nil {
			t.Errorf("unterminated native snapshot classified as definitive state %d", result)
		}
	}
}
