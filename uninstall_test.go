package main

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const retirementNativeFixture = "!\ninterface OpkgTun0\n ip address 198.18.0.1 255.255.255.252\n!\nobject-group fqdn Auto_Domains\n include example.net\n!\nobject-group fqdn RU_Segment\n include ru\n!\ndns-proxy\n route object-group RU_Segment ISP auto\n https upstream https://dns.google/dns-query dnsm\n filter profile Foreign description \"Unrelated\"\n filter profile Foreign dns53 upstream 192.168.1.1:53\n!\n"

func TestRetireNativeSafety(t *testing.T) {
	safe := retirementNativeFixture
	for name, raw := range map[string]string{"native-preserved": safe, "unrelated-policy": safe + "ip policy Other\n dns-proxy route object-group RU_Segment ISP auto\n!\n", "absent-interface": strings.Replace(safe, "interface OpkgTun0\n ip address 198.18.0.1 255.255.255.252\n!\n", "", 1), "crlf": strings.ReplaceAll(safe, "\n", "\r\n")} {
		t.Run(name, func(t *testing.T) {
			if e := retirementNativeSafe(raw, "OpkgTun0"); e != nil {
				t.Fatal(e)
			}
		})
	}
	for name, raw := range map[string]string{"global-tunnel": strings.Replace(safe, "RU_Segment ISP", "Auto_Domains OpkgTun0", 1), "policy-tunnel": safe + "ip policy Private\n dns-proxy route object-group RU_Segment opkgtun0 auto\n!\n", "static-tunnel": safe + "ip route 10.1.0.0/16 OpkgTun0\n!\n", "ads-profile": safe + "dns-proxy\n filter profile VWARD_ADS\n!\n", "foreign-ads-port": strings.Replace(safe, ":53", ":15353", 1), "ambiguous-route-index": strings.Replace(safe, " route object-group RU_Segment ISP auto", " route rule 0 disable", 1), "truncated": strings.TrimSuffix(safe, "!\n"), "unframed": strings.Replace(safe, "!\nobject-group fqdn RU_Segment", "object-group fqdn RU_Segment", 1), "orphan": safe + " orphan data\n!\n", "duplicate": safe + "object-group fqdn auto_domains\n include other.test\n!\n", "fake-frame": strings.Replace(safe, "!\nobject-group fqdn RU_Segment", "! extra\nobject-group fqdn RU_Segment", 1), "empty": "", "nul": safe + "\x00"} {
		t.Run(name, func(t *testing.T) {
			if e := retirementNativeSafe(raw, "OpkgTun0"); e == nil {
				t.Fatal("unsafe snapshot accepted")
			}
		})
	}
}
func retirementTestFiles(t *testing.T) (string, []retirementEntry, os.FileInfo, map[string]string) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "retired")
	var es []retirementEntry
	for _, name := range []string{"init", "probe", "binary"} {
		p := filepath.Join(root, name)
		b := []byte("fixture:" + name)
		if e := os.WriteFile(p, b, 0755); e != nil {
			t.Fatal(e)
		}
		hash := fmt.Sprintf("%x", sha256.Sum256(b))
		if name == "binary" {
			hash = ""
		}
		es = append(es, retirementEntry{p, name, hash})
	}
	self, e := os.Stat(es[2].active)
	if e != nil {
		t.Fatal(e)
	}
	foreign := map[string]string{"config.json": "secret subscription", "xray": "foreign xray", "user-rules": "native data", "ads-profiles": "old profile"}
	for n, v := range foreign {
		p := filepath.Join(root, n)
		if e = os.WriteFile(p, []byte(v), 0600); e != nil {
			t.Fatal(e)
		}
	}
	t.Cleanup(func() {
		for n, v := range foreign {
			b, e := os.ReadFile(filepath.Join(root, n))
			if e != nil || string(b) != v {
				t.Errorf("foreign %s changed", n)
			}
		}
	})
	return dir, es, self, foreign
}
func checkActive(t *testing.T, es []retirementEntry, self os.FileInfo) {
	t.Helper()
	for _, e := range es {
		if er := retirementExact(e.active, e.hash, self); er != nil {
			t.Fatal(er)
		}
	}
}
func checkRetired(t *testing.T, dir string, es []retirementEntry, self os.FileInfo) {
	t.Helper()
	for _, e := range es {
		if _, er := os.Lstat(e.active); !os.IsNotExist(er) {
			t.Fatal("active left", e.active, er)
		}
		if er := retirementExact(filepath.Join(dir, e.saved), e.hash, self); er != nil {
			t.Fatal(er)
		}
	}
}
func TestRetireRestoreLifecycle(t *testing.T) {
	dir, es, self, _ := retirementTestFiles(t)
	if e := retirementFiles(dir, es, self, false, false); e != nil {
		t.Fatal(e)
	}
	checkActive(t, es, self)
	if _, e := os.Lstat(dir); !os.IsNotExist(e) {
		t.Fatal("preview wrote retirement directory")
	}
	for i := 0; i < 2; i++ {
		if e := retirementFiles(dir, es, self, true, false); e != nil {
			t.Fatal(e)
		}
		checkRetired(t, dir, es, self)
	}
	if e := retirementFiles(dir, es, self, true, true); e != nil {
		t.Fatal(e)
	}
	checkActive(t, es, self)
	if _, e := os.Lstat(dir); !os.IsNotExist(e) {
		t.Fatal("retired left")
	}
	if e := retirementFiles(dir, es, self, true, true); e == nil {
		t.Fatal("restore without marker accepted")
	}
}
func TestRetireInterruptedEachRename(t *testing.T) {
	for n := 0; n <= 3; n++ {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			dir, es, self, _ := retirementTestFiles(t)
			if e := os.Mkdir(dir, 0700); e != nil {
				t.Fatal(e)
			}
			if e := os.WriteFile(filepath.Join(dir, "state"), []byte(retireState), 0600); e != nil {
				t.Fatal(e)
			}
			for _, entry := range es[:n] {
				if e := os.Rename(entry.active, filepath.Join(dir, entry.saved)); e != nil {
					t.Fatal(e)
				}
			}
			if e := retirementFiles(dir, es, self, true, false); e != nil {
				t.Fatal(e)
			}
			checkRetired(t, dir, es, self)
			if e := retirementFiles(dir, es, self, true, true); e != nil {
				t.Fatal(e)
			}
			checkActive(t, es, self)
		})
	}
}
func TestRestoreInterruptedEachRename(t *testing.T) {
	for n := 0; n <= 3; n++ {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			dir, es, self, _ := retirementTestFiles(t)
			if e := retirementFiles(dir, es, self, true, false); e != nil {
				t.Fatal(e)
			}
			for i := 0; i < n; i++ {
				entry := es[len(es)-1-i]
				if e := os.Rename(filepath.Join(dir, entry.saved), entry.active); e != nil {
					t.Fatal(e)
				}
			}
			if e := retirementFiles(dir, es, self, true, true); e != nil {
				t.Fatal(e)
			}
			checkActive(t, es, self)
		})
	}
}
func snapshotRetirementTestTree(t *testing.T, root string) map[string]string {
	t.Helper()
	snapshot := make(map[string]string)
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		value := fmt.Sprintf("%v", info.Mode())
		switch {
		case info.IsDir():
		case info.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			value += ":" + target
		case info.Mode().IsRegular():
			content, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			value += fmt.Sprintf(":%x", sha256.Sum256(content))
		default:
			return fmt.Errorf("unexpected file type in temporary fixture")
		}
		snapshot[rel] = value
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func TestRetireForeignFileRefusal(t *testing.T) {
	for _, mode := range []string{"modified", "symlink", "foreign-binary", "foreign-retired-dir", "fake-marker", "occupied-target", "foreign-extra-file"} {
		t.Run(mode, func(t *testing.T) {
			dir, es, self, _ := retirementTestFiles(t)
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			switch mode {
			case "modified":
				must(os.WriteFile(es[0].active, []byte("foreign"), 0755))
			case "symlink":
				must(os.Remove(es[0].active))
				must(os.Symlink(es[1].active, es[0].active))
			case "foreign-binary":
				// Build the replacement while the original still exists.
				// This makes the negative fixture independent of inode reuse.
				replacement := filepath.Join(filepath.Dir(dir), "replacement")
				must(os.WriteFile(replacement, []byte("foreign"), 0755))
				other, err := os.Lstat(replacement)
				must(err)
				if !other.Mode().IsRegular() || os.SameFile(self, other) {
					t.Fatal("fixture precondition: replacement must have distinct identity")
				}
				must(os.Rename(replacement, es[2].active))
				actual, err := os.Lstat(es[2].active)
				must(err)
				if !actual.Mode().IsRegular() || !os.SameFile(other, actual) || os.SameFile(self, actual) {
					t.Fatal("fixture precondition: distinct replacement identity was not retained")
				}
			case "foreign-retired-dir":
				must(os.Mkdir(dir, 0755))
				must(os.Chmod(dir, 0755))
			case "fake-marker":
				must(os.Mkdir(dir, 0700))
				must(os.WriteFile(filepath.Join(dir, "state"), []byte("unknown"), 0600))
			case "occupied-target":
				must(os.Mkdir(dir, 0700))
				must(os.WriteFile(filepath.Join(dir, "state"), []byte(retireState), 0600))
				must(os.WriteFile(filepath.Join(dir, es[0].saved), []byte("foreign"), 0600))
			case "foreign-extra-file":
				must(os.Mkdir(dir, 0700))
				must(os.WriteFile(filepath.Join(dir, "state"), []byte(retireState), 0600))
				must(os.WriteFile(filepath.Join(dir, "foreign"), []byte("untouched"), 0600))
			}
			root := filepath.Dir(dir)
			before := snapshotRetirementTestTree(t, root)
			for _, apply := range []bool{false, true} {
				if e := retirementFiles(dir, es, self, apply, false); e == nil {
					t.Fatalf("unsafe accepted (apply=%v)", apply)
				}
				if after := snapshotRetirementTestTree(t, root); !maps.Equal(before, after) {
					t.Fatalf("retirement refusal changed temporary fixture (apply=%v)", apply)
				}
			}
		})
	}
}
func TestRetireBusyLock(t *testing.T) {
	p := filepath.Join(t.TempDir(), "runtime", "lock")
	a, e := retirementLock(p)
	if e != nil {
		t.Fatal(e)
	}
	if b, e := retirementLock(p); e == nil {
		b.Close()
		t.Fatal("busy lock accepted")
	}
	a.Close()
	b, e := retirementLock(p)
	if e != nil {
		t.Fatal(e)
	}
	b.Close()
	os.Remove(p)
	os.Symlink("missing", p)
	if b, e := retirementLock(p); e == nil {
		b.Close()
		t.Fatal("symlink accepted")
	}
}

func TestRetireIndirectNativeGateway(t *testing.T) {
	for _, raw := range []string{retirementNativeFixture + "ip route 10.2.0.0/16 198.18.0.2\n!\n", strings.ReplaceAll(retirementNativeFixture, "198.18.0.1", "10.10.0.1") + "ip route 10.2.0.0/16 10.10.0.2\n!\n", strings.ReplaceAll(retirementNativeFixture, " ip address 198.18.0.1 255.255.255.252\n", ""), retirementNativeFixture + "interface OpkgTun0\n ip address 198.18.0.1 255.255.255.252\n!\n"} {
		if e := retirementNativeSafe(raw, "OpkgTun0"); e == nil {
			t.Fatal("indirect/ambiguous dependency accepted")
		}
	}
}

func TestRetireProcessOwnership(t *testing.T) {
	root := t.TempDir()
	proc := filepath.Join(root, "proc")
	os.Mkdir(proc, 0700)
	v := filepath.Join(root, "vward")
	x := filepath.Join(root, "xray")
	os.WriteFile(v, []byte("v"), 0755)
	os.WriteFile(x, []byte("x"), 0755)
	self, _ := os.Stat(v)
	add := func(pid, exe, args string) {
		d := filepath.Join(proc, pid)
		os.Mkdir(d, 0700)
		os.Symlink(exe, filepath.Join(d, "exe"))
		os.WriteFile(filepath.Join(d, "cmdline"), []byte(args), 0600)
	}
	add("8", v, "vward\x00uninstall\x00--apply\x00")
	add("9", x, "xray\x00run\x00-c\x00/foreign/xray.json\x00")
	if e := retirementProcessesSafe(proc, self, 8, "/tmp/vward1/xray.json", x); e != nil {
		t.Fatal(e)
	}
	add("10", v, "vward\x00run\x00")
	if e := retirementProcessesSafe(proc, self, 8, "/tmp/vward1/xray.json", x); e == nil {
		t.Fatal("custom vward accepted")
	}
	os.RemoveAll(filepath.Join(proc, "10"))
	add("11", x, "xray\x00run\x00-c\x00/tmp/vward1/xray.json\x00")
	if e := retirementProcessesSafe(proc, self, 8, "/tmp/vward1/xray.json", x); e == nil {
		t.Fatal("orphaned owned xray accepted")
	}
}

func TestRetireScopedComponents(t *testing.T) {
	foreignVPN := retirementNativeFixture + "ip route 10.77.0.0/16 OpkgTun0\n!\n"
	if e := retirementNativeSafeMode(foreignVPN, "OpkgTun0", false, true); e != nil {
		t.Fatalf("ADS-only retirement blocked by foreign VPN: %v", e)
	}
	if e := retirementNativeSafeMode(foreignVPN, "OpkgTun0", true, false); e == nil {
		t.Fatal("VPN dependency ignored")
	}
	activeADS := retirementNativeFixture + "dns-proxy\n filter profile VWARD_ADS description VWARD ADS BASE\n filter profile VWARD_ADS dns53 upstream 192.168.9.1:15353\n!\n"
	if e := retirementNativeSafeMode(activeADS, "OpkgTun0", true, false); e != nil {
		t.Fatalf("VPN-only removal blocked by remaining ADS: %v", e)
	}
	if e := retirementNativeSafeMode(activeADS, "OpkgTun0", false, true); e == nil {
		t.Fatal("ADS dependency ignored")
	}
	nested := retirementNativeFixture + "interface Wireguard0\n description User\n ip address 10.77.0.1 255.255.255.0\n wireguard peer synthetic\n  allow-ips 10.99.0.0 255.255.0.0\n !\n up\n!\n\x1b[K"
	if e := retirementNativeSafeMode(nested, "OpkgTun0", true, true); e != nil {
		t.Fatal(e)
	}
	if e := retirementNativeSafeMode(nested+"\x1b[H", "OpkgTun0", true, true); e == nil {
		t.Fatal("unexpected escape accepted")
	}
}
func TestRetirementSelection(t *testing.T) {
	for _, tc := range []struct {
		mode, want     string
		vpn, ads, full bool
	}{
		{"all", "ads", false, true, false}, {"all", "vpn", true, false, false}, {"all", "all", true, true, true},
		{"ads", "all", false, true, true}, {"vpn", "all", true, false, true}, {"ads", "vpn", false, false, false},
	} {
		c := defaults()
		c.Components = tc.mode
		v, a, f := retirementSelection(c, tc.want)
		if v != tc.vpn || a != tc.ads || f != tc.full {
			t.Fatalf("%+v => %v %v %v", tc, v, a, f)
		}
	}
}
