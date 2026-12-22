package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInventoryRecommendations(t *testing.T) {
	cases := []struct {
		ram  int
		want string
	}{{95, ""}, {128, "peter-lowe"}, {240, "hagezi-light"}, {245, "hagezi-light"}, {480, "hagezi-normal"}, {960, "hagezi-pro"}}
	for _, tc := range cases {
		d := t.TempDir()
		p := filepath.Join(d, "owner.json")
		os.Chmod(d, 0700)
		os.WriteFile(p, []byte(`{"devices":[{"mac":"00:11:22:33:44:55","vendor":"realme"},{"mac":"00:11:22:33:44:66","vendor":"HONOR"},{"mac":"02:11:22:33:44:55","vendor":"samsung"},{"mac":"00:11:22:33:44:77","vendor":"apple","disabled":true}]}`), 0600)
		raw := `{"host":[{"mac":"00:11:22:33:44:55","ip":"192.168.1.5","active":true,"registered":true},{"mac":"00:11:22:33:44:66","ip":"192.168.1.6","active":true,"registered":true,"name":"Huawei"},{"mac":"02:11:22:33:44:55","ip":"192.168.1.7","active":true,"registered":true},{"mac":"00:11:22:33:44:77","ip":"192.168.1.8","active":true,"registered":true},{"mac":"00:11:22:33:44:99","ip":"192.168.1.9","active":true,"registered":true,"manufacturer":"Apple","hostname":"iPhone"},{"mac":"00:11:22:33:44:aa","ip":"192.168.1.10","active":false,"registered":true}]}`
		out, e := inventoryPlan(strings.NewReader(raw), p, "", tc.ram)
		if e != nil {
			t.Fatal(e)
		}
		if out.Base != tc.want || out.OnlineDevices != 5 || out.UnknownDevices != 2 || (tc.ram >= 96 && (len(out.Recommendations) != 1 || out.Recommendations[0].Source != "native.oppo-realme" || out.Recommendations[0].Coverage != "unverified")) || out.Identity != "unverified" {
			t.Fatalf("%+v", out)
		}
		b, _ := json.Marshal(out)
		for _, v := range []string{"00:11:", "192.168.", "iPhone", "Huawei", "native.huawei", "native.samsung", "native.apple"} {
			if bytes.Contains(b, []byte(v)) {
				t.Fatalf("leak/false candidate %q", v)
			}
		}
	}
}
func TestInventoryAmbiguityAndMalformed(t *testing.T) {
	d := t.TempDir()
	os.Chmod(d, 0700)
	p := filepath.Join(d, "owner.json")
	os.WriteFile(p, []byte(`{"manual_base":"peter-lowe","devices":[{"mac":"00:11:22:33:44:55","vendor":"realme"}]}`), 0600)
	for _, raw := range []string{
		`{"host":[],"hosts":[]}`,
		`{"host":[{"active":true,"active":false}]}`,
		`{"host":null}`,
		`{"host":[]}{ }`,
		`{"unexpected":[]}`,
	} {
		if _, e := inventoryPlan(strings.NewReader(raw), p, "", 256); e == nil {
			t.Fatalf("accepted malformed %s", raw)
		}
	}
	for _, raw := range []string{
		`{"hosts":{"1":{"mac":"00:11:22:33:44:55","ip":"192.168.1.5","active":true,"registered":true},"2":{"mac":"00:11:22:33:44:55","ip":"192.168.1.6","active":false}}}`,
		`{"host":[{"mac":"00:11:22:33:44:55","ip":"192.168.1.5","active":true,"registered":true},{"mac":"00:11:22:33:44:66","ip":"192.168.1.5","active":true,"registered":true}]}`,
		`{"host":[{"mac":"00:11:22:33:44:55","ip":"192.168.1.5","active":true,"registered":false}]}`,
	} {
		out, e := inventoryPlan(strings.NewReader(raw), p, "", 512)
		if e != nil || len(out.Recommendations) != 0 || out.Base != "peter-lowe" || out.BaseMode != "manual" {
			t.Fatalf("%+v %v", out, e)
		}
	}
	os.Chmod(p, 0644)
	if _, e := inventoryPlan(strings.NewReader(`{"host":[]}`), p, "", 256); e == nil {
		t.Fatal("unprivate annotations")
	}
}

func TestInventoryBoundedAndMemory(t *testing.T) {
	var out bytes.Buffer
	if e := reviewFilterInventory([]string{"-ram-mib", "128"}, strings.NewReader(`{"host":[]}`), &out); e != nil {
		t.Fatal(e)
	}
	var res inventoryResult
	if e := json.Unmarshal(out.Bytes(), &res); e != nil || res.RAMMiB > 128 || !res.InventoryAvailable || res.Identity != "unverified" {
		t.Fatalf("%+v %v", res, e)
	}
	if _, e := inventoryPlan(strings.NewReader(strings.Repeat(" ", inventoryLimit+1)), "", "", 256); e == nil {
		t.Fatal("oversized inventory")
	}
	if _, e := inventoryPlan(strings.NewReader(`{"host":[{"MAC":"00:11:22:33:44:55","mac":"00:11:22:33:44:66"}]}`), "", "", 256); e == nil {
		t.Fatal("duplicate case key")
	}
}

func TestUnknownOwnerLabel(t *testing.T) {
	dir := t.TempDir()
	if e := os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	f := filepath.Join(dir, "owner.json")
	body := `{"devices":[{"mac":"00:11:22:33:44:55","vendor":"  "}]}`
	if e := os.WriteFile(f, []byte(body), 0600); e != nil {
		t.Fatal(e)
	}
	rows := `{"host":[{"mac":"00:11:22:33:44:55","ip":"192.0.2.3","active":true,"registered":true}]}`
	res, e := inventoryPlan(strings.NewReader(rows), f, "", 256)
	if e != nil || res.UnknownDevices != 1 || len(res.Recommendations) != 0 {
		t.Fatal(res, e)
	}
	if e = os.WriteFile(f, []byte("null"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = inventoryPlan(strings.NewReader(rows), f, "", 256); e == nil {
		t.Fatal("null owner file")
	}
}
