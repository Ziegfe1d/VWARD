package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func loadFrontOrigin(dir, key string, now time.Time) map[string]bool {
	ids, _ := readFrontOrigin(dir, key, now)
	return ids
}

// A stopped process must never carry an active fallback into a replacement.
// Only the exact previously proven service, unchanged topology and boot may vote afresh.
func TestFrontOriginReceiptIsolation(t *testing.T) {
	if dir := os.Getenv("VWARD_TEST_ONLY_ORIGIN_CHILD"); dir != "" {
		got := loadFrontOrigin(dir, os.Getenv("VWARD_TEST_ONLY_ORIGIN_KEY"), time.Now())
		if len(got) != 1 || !got["foo"] {
			t.Fatal("new process did not read exact predecessor", got)
		}
		return
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	o := frontOwner{"LAN", "Profile"}
	d := &frontDispatch{native: nativeFrontObservation{State: "observed", ConfigSHA: strings.Repeat("a", 64), Ordinary: "8.8.8.8:53", OrdinaryServers: []string{"8.8.8.8:53", "1.1.1.1:53"}, OrdinaryDevice: "wan", VPNDevice: "tun", VPNTunnel: "OpkgTun0"}, statusDevice: "tun", statusIndex: 4, dohViaVPN: true, selection: strings.Repeat("b", 64)}
	key := frontOriginKey(d, o, "stamp", "boot-x")
	if key == "" {
		t.Fatal("missing verified key")
	}
	if err := saveFrontOrigin(dir, key, map[string]bool{"foo": true}, now); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestFrontOriginReceiptIsolation$")
	cmd.Env = append(os.Environ(), "VWARD_TEST_ONLY_ORIGIN_CHILD="+dir, "VWARD_TEST_ONLY_ORIGIN_KEY="+key)
	if b, e := cmd.CombinedOutput(); e != nil {
		t.Fatalf("new process: %v %s", e, b)
	}
	one := loadFrontOrigin(dir, key, now)
	if !one["foo"] || one["bar"] {
		t.Fatal("wrong origin", one)
	}
	for _, k := range []string{frontOriginKey(d, frontOwner{"Other", "Profile"}, "stamp", "boot-x"), frontOriginKey(d, o, "stamp-changed", "boot-x"), frontOriginKey(d, o, "stamp", "boot-y"), ""} {
		if len(loadFrontOrigin(dir, k, now)) != 0 {
			t.Fatal("foreign origin", k)
		}
	}
	for _, f := range []func(*frontDispatch){func(v *frontDispatch) { v.statusIndex++ }, func(v *frontDispatch) { v.dohViaVPN = false }, func(v *frontDispatch) { v.native.OrdinaryServers = []string{"8.8.8.8:53"} }, func(v *frontDispatch) { v.native.ConfigSHA = strings.Repeat("e", 64) }, func(v *frontDispatch) { v.selection = strings.Repeat("f", 64) }} {
		cp := *d
		f(&cp)
		if len(loadFrontOrigin(dir, frontOriginKey(&cp, o, "stamp", "boot-x"), now)) != 0 {
			t.Fatal("changed route or selection retained old origin")
		}
	}
	for _, tm := range []time.Time{now.Add(-time.Minute), now.Add(24*time.Hour + time.Second)} {
		if len(loadFrontOrigin(dir, key, tm)) != 0 {
			t.Fatal("stale/future origin")
		}
	}
	p := filepath.Join(dir, frontOriginName)
	raw, e := os.ReadFile(p)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(p, append(raw, []byte("foo\n")...), 0600); e != nil {
		t.Fatal(e)
	}
	if len(loadFrontOrigin(dir, key, now)) != 0 {
		t.Fatal("malformed duplicate accepted")
	}
}

func TestFrontOriginReceiptPrivateAndCanonical(t *testing.T) {
	dir := t.TempDir()
	if e := os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	now := time.Now()
	key := strings.Repeat("a", 64)
	path := filepath.Join(dir, frontOriginName)
	body := fmt.Sprintf("%d\nfoo\nfoo\n", now.Unix())
	if e := frontAtomic(dir, frontOriginName, []byte(frontStampDigest(key+"\n"+body)+"\n"+body)); e != nil {
		t.Fatal(e)
	}
	if len(loadFrontOrigin(dir, key, now)) != 0 {
		t.Fatal("duplicate inside intact frame accepted")
	}
	if e := saveFrontOrigin(dir, key, map[string]bool{"foo": true}, now); e != nil {
		t.Fatal(e)
	}
	if e := os.Chmod(path, 0644); e != nil {
		t.Fatal(e)
	}
	if len(loadFrontOrigin(dir, key, now)) != 0 {
		t.Fatal("public evidence accepted")
	}
	if e := os.Rename(path, path+".target"); e != nil {
		t.Fatal(e)
	}
	if e := os.Chmod(path+".target", 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(path+".target", path); e != nil {
		t.Fatal(e)
	}
	if len(loadFrontOrigin(dir, key, now)) != 0 {
		t.Fatal("symlink evidence accepted")
	}
}
