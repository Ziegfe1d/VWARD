package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/netip"
	"strings"
	"testing"
)

func TestDirectPreviewSketch(t *testing.T) {
	header := "sl local_address rem_address st\n"
	src := netip.MustParseAddr("192.0.2.19")
	scan := func(body string, v6 bool, candidate netip.Addr, order binary.ByteOrder) (port53Observation, error) {
		return scan53(strings.NewReader(header+body), v6, candidate, order)
	}
	for _, pair := range []struct {
		order   binary.ByteOrder
		encoded string
	}{{binary.LittleEndian, "130200C0"}, {binary.BigEndian, "C0000213"}} {
		o, e := scan("0: "+pair.encoded+":0035 00000000:0000 07\n", false, src, pair.order)
		if e != nil || o.Candidate != 1 || o.Wildcard != 0 {
			t.Fatal(o, e)
		}
	}
	o, e := scan("0: 00000000000000000000000000000000:0035 00000000000000000000000000000000:0000 0A\n", true, src, binary.LittleEndian)
	if e != nil || o.Wildcard != 1 {
		t.Fatal(o, e)
	}
	for _, bad := range []string{"0: junk\n", "0: 00000000:JUNK 00000000:0000 0A\n", strings.Repeat("x", max53Table+1)} {
		if _, e = scan(bad, false, src, binary.LittleEndian); e == nil {
			t.Fatal("incomplete table accepted")
		}
	}
}
func TestDirectPreviewNoAuthorization(t *testing.T) {
	const name = "br0"
	a := netip.MustParseAddr("192.168.10.53")
	cfg := directPreviewInput{iface: name, addr: a}
	clean := func(v6 bool, a netip.Addr, p string) (port53Observation, error) { return port53Observation{}, nil }
	found := func(s string, a netip.Addr) (string, error) { return "unique_up", nil }
	p := evaluateDirectPreview(cfg, clean, found)
	if p.Admission != "hold" || p.CanApply || p.WriteAuthorized || p.Reason != "traffic_and_native_learning_unverified" {
		t.Fatal(p)
	}
	bind := func(v6 bool, a netip.Addr, p string) (port53Observation, error) {
		if p == "udp6" {
			return port53Observation{Wildcard: 1}, nil
		}
		return port53Observation{}, nil
	}
	if p = evaluateDirectPreview(cfg, bind, found); p.CanApply || p.Reason != "port53_overlap_observed" {
		t.Fatal(p)
	}
	partial := func(v6 bool, a netip.Addr, p string) (port53Observation, error) {
		if p == "udp6" {
			return port53Observation{}, errors.New("missing")
		}
		return port53Observation{}, nil
	}
	if p = evaluateDirectPreview(cfg, partial, found); p.CanApply || p.Reason != "socket_inventory_incomplete" {
		t.Fatal(p)
	}
	if p = evaluateDirectPreview(cfg, clean, func(s string, a netip.Addr) (string, error) { return "not_assigned", nil }); p.Reason != "candidate_not_unique_on_up_interface" {
		t.Fatal(p)
	}
	if p = evaluateDirectPreview(directPreviewInput{}, clean, found); p.Reason != "no_candidate_selected" {
		t.Fatal(p)
	}
}
func TestDirectPreviewCLIInvalid(t *testing.T) {
	for _, args := range [][]string{{"--apply"}, {"-interface", "../../dev"}, {"-address", "192.168.1.1"}, {"-interface", "lo", "-address", "127.0.0.1"}, {"-interface", "br0", "-address", "8.8.8.8"}, {"-interface", "br0", "-address", "fe80::100%br0"}} {
		if run(append([]string{"front-direct-preview"}, args...)) == nil {
			t.Fatal(args)
		}
	}
}

func TestDirectPreviewCommandProducesOnlyUnprivilegedSummary(t *testing.T) {
	var b bytes.Buffer
	if e := directPreviewCLI(nil, &b); e != nil {
		t.Fatal(e)
	}
	var v directPreviewResult
	if e := json.Unmarshal(b.Bytes(), &v); e != nil || len(v.Transports) != 4 || v.Schema != 1 || v.Admission != "hold" || v.Reason == "" || v.CanApply || v.WriteAuthorized || v.ClientPathVerified || v.NativeFQDNVerified {
		t.Fatal(v, e)
	}
	if strings.Contains(b.String(), "device_mac") || strings.Contains(b.String(), "remote_address") || strings.Contains(b.String(), "127.0.0.1") {
		t.Fatal("not aggregate-only")
	}
}
