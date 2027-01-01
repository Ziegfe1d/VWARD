package main

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"vward/internal/labidentity"
)

// Closed marker fixtures only. These tests exercise existing parameterized
// rename/journal helpers, not installer orchestration, real ownership, live
// isolation, TOCTOU safety, or physical crash durability. The shell installer,
// disk-full/read-only/short-write and readback/save ACK failure branches remain
// HOLD: the existing helpers do not safely inject those failures. No production
// paths or processes are used, and no competing lifecycle implementation exists.
const labLifecycleFingerprint = "synthetic-fingerprint"

type labLifecycleFixture struct {
	root string
	paths reinstallPaths
	dir string
	self os.FileInfo
	digests map[string]string
	sentinels map[string]string
	mode labidentity.Mode
}

func labLifecycleMust(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func labLifecycleWrite(t *testing.T, path, value string) {
	t.Helper()
	labLifecycleMust(t, os.WriteFile(path, []byte(value), 0600))
}

func labLifecycleAbsent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatal("expected missing fixture entry", err)
	}
}

func labLifecycleTreeUnchanged(t *testing.T, root string, before map[string]string) {
	t.Helper()
	if !maps.Equal(before, snapshotRetirementTestTree(t, root)) {
		t.Fatal("synthetic tree changed")
	}
}

func labLifecycleNew(t *testing.T, mode labidentity.Mode) labLifecycleFixture {
	t.Helper()
	req := labidentity.Request{
		FixtureRoot: "/tmp/vward-lab-test-lifecycle", RunID: "marker", Mode: mode,
	}
	if mode == labidentity.All || mode == labidentity.VPN {
		req.ProbePort = 20001
	}
	if mode == labidentity.All || mode == labidentity.ADS {
		req.ADSPorts = [4]uint16{20002, 20003, 20004, 20005}
	}
	plan, err := labidentity.Build(req)
	labLifecycleMust(t, err)
	if labidentity.Check(plan, labidentity.Snapshot{Complete: true}).Status != labidentity.ModelClear {
		t.Fatal("synthetic namespace consistency failed")
	}
	// The lexical model is deliberately NOT the source of actual fixture paths.
	root := t.TempDir()
	home := filepath.Join(root, "lab-home")
	labLifecycleMust(t, os.Mkdir(home, 0700))
	f := labLifecycleFixture{
		root: root, dir: filepath.Join(home, "retired"), mode: mode,
		paths: reinstallPaths{Home: home, Journal: filepath.Join(root, "lab-journal"), Xray: filepath.Join(root, "foreign-engine-marker")},
		digests: make(map[string]string),
		sentinels: map[string]string{
			filepath.Join(root, "stable-marker"): "stable marker only",
			filepath.Join(root, "foreign-marker"): "foreign marker only",
			filepath.Join(root, "foreign-engine-marker"): "other engine marker only",
		},
	}
	for path, body := range f.sentinels {
		labLifecycleWrite(t, path, body)
	}
	labLifecycleWrite(t, filepath.Join(home, "config.json"), "synthetic configuration marker only")
	for _, name := range []string{"managed-hash-marker", "managed-identity-marker"} {
		active := filepath.Join(root, name)
		body := "synthetic:" + name
		labLifecycleWrite(t, active, body)
		hash := fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
		f.digests[name] = hash
		entry := retirementEntry{active: active, saved: name, hash: hash}
		if name == "managed-identity-marker" {
			entry.hash = ""
			f.self, err = os.Lstat(active)
			labLifecycleMust(t, err)
		}
		f.paths.Entries = append(f.paths.Entries, entry)
	}
	t.Cleanup(func(){ f.checkSentinels(t) })
	return f
}

func (f labLifecycleFixture) checkSentinels(t *testing.T) {
	t.Helper()
	for path, want := range f.sentinels {
		b,err := os.ReadFile(path)
		if err != nil || string(b) != want {
			t.Error("stable or foreign synthetic marker changed")
		}
	}
}

func (f labLifecycleFixture) checkFiles(t *testing.T, home string, retired bool) {
	t.Helper()
	for _, entry := range f.paths.Entries {
		active, saved := entry.active, filepath.Join(home, "retired", entry.saved)
		path, absent := active, saved
		if retired { path, absent = saved, active }
		labLifecycleAbsent(t, absent)
		labLifecycleMust(t, retirementExact(path, entry.hash, f.self))
		hash, err := fileDigest(path)
		labLifecycleMust(t, err)
		if hash != f.digests[entry.saved] {
			t.Fatal("managed marker digest changed")
		}
	}
	config,err := os.ReadFile(filepath.Join(home,"config.json"))
	if err != nil || string(config) != "synthetic configuration marker only" {
		t.Fatal("configuration marker changed")
	}
	f.checkSentinels(t)
}

func (f labLifecycleFixture) ready(t *testing.T, restore bool) {
	t.Helper()
	labLifecycleMust(t, retirementFiles(f.dir, f.paths.Entries, f.self, true, false))
	f.checkFiles(t, f.paths.Home, true)
	vpn := f.mode == labidentity.All || f.mode == labidentity.VPN
	ads := f.mode == labidentity.All || f.mode == labidentity.ADS
	labLifecycleMust(t, f.paths.recordRetirementMode(string(f.mode), vpn, ads, "-", restore))
	before := snapshotRetirementTestTree(t, f.root)
	r,err := f.paths.inspect()
	labLifecycleMust(t, err)
	if r.Mode != string(f.mode) || r.VPN != vpn || r.ADS != ads || r.Restore != restore || r.Xray != "-" || !maps.Equal(r.Files, f.digests) {
		t.Fatal("synthetic retirement receipt mismatch")
	}
	labLifecycleTreeUnchanged(t, f.root, before)
}

func (f labLifecycleFixture) archive(t *testing.T) string {
	t.Helper()
	a, err := f.paths.archive(labLifecycleFingerprint)
	labLifecycleMust(t, err)
	// Guard the helper-returned path before any fixture read or rename.
	if filepath.Base(a) != "previous" || filepath.Dir(filepath.Dir(a)) != f.root {
		t.Fatal("archive escaped synthetic fixture")
	}
	labLifecycleAbsent(t, f.paths.Home)
	f.checkFiles(t, a, true)
	j, err := f.paths.journal()
	labLifecycleMust(t, err)
	if j.Archive != a || j.Native != labLifecycleFingerprint {
		t.Fatal("synthetic journal mismatch")
	}
	return a
}

func TestLabLifecycleNoTouch(t *testing.T) {
	for _, mode := range []labidentity.Mode{labidentity.All, labidentity.VPN, labidentity.ADS} {
		t.Run(string(mode),func(t *testing.T){
			f:=labLifecycleNew(t,mode)
			before:=snapshotRetirementTestTree(t,f.root)
			labLifecycleMust(t,retirementFiles(f.dir,f.paths.Entries,f.self,false,false))
			f.checkFiles(t,f.paths.Home,false)
			labLifecycleAbsent(t,f.dir)
			labLifecycleAbsent(t,f.paths.Journal)
			labLifecycleTreeUnchanged(t,f.root,before)
			if _,err:=f.paths.inspect();err==nil {
				t.Fatal("unrecorded retirement accepted")
			}
			labLifecycleTreeUnchanged(t,f.root,before)
		})
	}
}

func TestLabRetirementRoundTrip(t *testing.T) {
	f:=labLifecycleNew(t,labidentity.All)
	original:=snapshotRetirementTestTree(t,f.root)
	for i:=0;i<2;i++ {
		labLifecycleMust(t,retirementFiles(f.dir,f.paths.Entries,f.self,true,false))
		f.checkFiles(t,f.paths.Home,true)
		retired:=snapshotRetirementTestTree(t,f.root)
		labLifecycleMust(t,retirementFiles(f.dir,f.paths.Entries,f.self,false,true))
		labLifecycleTreeUnchanged(t,f.root,retired)
		labLifecycleMust(t,retirementFiles(f.dir,f.paths.Entries,f.self,true,false))
		labLifecycleTreeUnchanged(t,f.root,retired)
		labLifecycleMust(t,retirementFiles(f.dir,f.paths.Entries,f.self,true,true))
		f.checkFiles(t,f.paths.Home,false)
		labLifecycleAbsent(t,f.dir)
		labLifecycleTreeUnchanged(t,f.root,original)
		if err:=retirementFiles(f.dir,f.paths.Entries,f.self,true,true);err==nil {
			t.Fatal("second restore without marker accepted")
		}
		labLifecycleTreeUnchanged(t,f.root,original)
	}
}

func TestLabLifecycleForeignPreservation(t *testing.T) {
	for _,kind:=range []string{"unknown-identity","missing","changed","foreign-target","alias"} {
		t.Run(kind,func(t *testing.T){
			f:=labLifecycleNew(t,labidentity.All)
			first:=f.paths.Entries[0]
			switch kind {
			case "unknown-identity":
				f.self=nil
			case "missing":
				labLifecycleMust(t,os.Remove(first.active))
			case "changed":
				labLifecycleWrite(t,first.active,"changed marker")
			case "foreign-target":
				labLifecycleMust(t,os.Mkdir(f.dir,0700))
				labLifecycleWrite(t,filepath.Join(f.dir,"state"),retireState)
				labLifecycleWrite(t,filepath.Join(f.dir,first.saved),"foreign target marker")
			case "alias":
				labLifecycleMust(t,os.Remove(first.active))
				labLifecycleMust(t,os.Symlink(filepath.Join(f.root,"foreign-marker"),first.active))
			}
			before:=snapshotRetirementTestTree(t,f.root)
			for _,apply:=range []bool{false,true} {
				if err:=retirementFiles(f.dir,f.paths.Entries,f.self,apply,false);err==nil {
					t.Fatal("unconfirmed synthetic marker accepted")
				}
				labLifecycleTreeUnchanged(t,f.root,before)
			}
		})
	}
}

func TestLabReinstallRecovery(t *testing.T) {
	for _,mode:=range []labidentity.Mode{labidentity.All,labidentity.VPN,labidentity.ADS} {
		t.Run(string(mode),func(t *testing.T){
			f:=labLifecycleNew(t,mode)
			f.ready(t,mode!=labidentity.ADS)
			oldHome:=snapshotRetirementTestTree(t,f.paths.Home)
			a:=f.archive(t)
			archived:=snapshotRetirementTestTree(t,f.root)
			if err:=f.paths.recover("changed-synthetic-fingerprint");err==nil {
				t.Fatal("changed fingerprint accepted")
			}
			labLifecycleTreeUnchanged(t,f.root,archived)
			// An unrelated active marker must not be overwritten by recovery.
			active:=f.paths.Entries[0].active
			labLifecycleWrite(t,active,"new foreign active marker")
			conflict:=snapshotRetirementTestTree(t,f.root)
			if err:=f.paths.recover(labLifecycleFingerprint);err==nil {
				t.Fatal("foreign active marker accepted")
			}
			labLifecycleTreeUnchanged(t,f.root,conflict)
			labLifecycleMust(t,os.Remove(active)) // only the test-created conflict
			labLifecycleTreeUnchanged(t,f.root,archived)
			labLifecycleMust(t,f.paths.recover(labLifecycleFingerprint))
			labLifecycleAbsent(t,a)
			labLifecycleAbsent(t,f.paths.Journal)
			f.checkFiles(t,f.paths.Home,true)
			labLifecycleTreeUnchanged(t,f.paths.Home,oldHome)
			if _,err:=f.paths.inspect();err!=nil {t.Fatal(err)}
			after:=snapshotRetirementTestTree(t,f.root)
			if err:=f.paths.recover(labLifecycleFingerprint);err==nil {
				t.Fatal("repeat recovery without journal accepted")
			}
			labLifecycleTreeUnchanged(t,f.root,after)
		})
	}
}

func TestLabLifecycleInterruptedFixtures(t *testing.T) {
	for _,stage:=range []string{"before-archive-rename","after-archive-rename","after-recovery-rename","new-home-pending"} {
		t.Run(stage,func(t *testing.T){
			f:=labLifecycleNew(t,labidentity.All)
			f.ready(t,true)
			oldHome:=snapshotRetirementTestTree(t,f.paths.Home)
			var archive string
			switch stage {
			case "before-archive-rename":
				// Existing journal format with the old home not yet moved.
				reserve:=filepath.Join(f.root,".vward-reserve-marker")
				labLifecycleMust(t,os.Mkdir(reserve,0700))
				archive=filepath.Join(reserve,"previous")
				labLifecycleMust(t,writeReinstallJSON(f.paths.Journal,reinstallJournal{Archive:archive,Native:labLifecycleFingerprint}))
			default:
				archive=f.archive(t)
				if stage=="after-recovery-rename" {
					labLifecycleMust(t,os.Rename(archive,f.paths.Home))
				}
				if stage=="new-home-pending" {
					labLifecycleMust(t,os.Mkdir(f.paths.Home,0700))
					labLifecycleWrite(t,filepath.Join(f.paths.Home,"install.pending"),"synthetic new-home pending marker")
				}
			}
			if stage=="new-home-pending" {
				before:=snapshotRetirementTestTree(t,f.root)
				if err:=f.paths.recover(labLifecycleFingerprint);err==nil {
					t.Fatal("pending new home accepted")
				}
				labLifecycleTreeUnchanged(t,f.root,before)
				f.checkFiles(t,archive,true)
				return
			}
			labLifecycleMust(t,f.paths.recover(labLifecycleFingerprint))
			labLifecycleAbsent(t,archive)
			labLifecycleAbsent(t,f.paths.Journal)
			labLifecycleTreeUnchanged(t,f.paths.Home,oldHome)
			f.checkFiles(t,f.paths.Home,true)
		})
	}
}
