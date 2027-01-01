package main

// Fixture-only read-only prototype. This is intentionally a _test.go file:
// no production CLI, default path, install, process, network or journal writer
// is connected to this plan. A later production implementation must separately
// validate authenticated ownership and race-safe filesystem access.
import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

type reinstallLayoutPaths struct {
	Legacy, Canonical                reinstallPaths
	LegacyShare, CanonicalShare      string
	LegacyRuntime, CanonicalRuntime  string
	LegacyLog, CanonicalLog          string
}

type layoutFileEvidence struct {
	SHA  string
	Mode os.FileMode
}

type layoutPlanEvidence struct {
	Layout, Native string
	Files          map[string]layoutFileEvidence
}

type layoutPlan struct {
	Mode                           string
	HomeFrom, HomeTo               string
	ShareFrom, ShareTo             string
	ConfigFields                   []string
}

func inspectReinstallLayout(p reinstallLayoutPaths, proof layoutPlanEvidence, fingerprint func() (string, error)) (layoutPlan, error) {
	hold := func() (layoutPlan, error) {
		return layoutPlan{}, errors.New("layout fixture HOLD: incomplete or ambiguous evidence")
	}
	// The initial fixture only inspects separately named sibling layouts.
	// Runtime/log parameters below are strings and are never opened.
	paths := []string{p.Legacy.Home, p.Canonical.Home, p.LegacyShare, p.CanonicalShare, p.Legacy.Journal,
		p.LegacyRuntime, p.CanonicalRuntime, p.LegacyLog, p.CanonicalLog}
	seen := map[string]bool{}
	for _, path := range paths {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path || seen[path] {
			return hold()
		}
		seen[path] = true
	}
	if p.Legacy.Journal != p.Canonical.Journal ||
		filepath.Dir(p.Legacy.Home) != filepath.Dir(p.Canonical.Home) ||
		filepath.Dir(p.LegacyShare) != filepath.Dir(p.CanonicalShare) ||
		filepath.Dir(p.Legacy.Journal) != filepath.Dir(p.Legacy.Home) {
		return hold()
	}
	for i, path := range paths[:5] {
		for _, other := range paths[:5] {
			if other != path && strings.HasPrefix(other, path+string(os.PathSeparator)) {
				return hold()
			}
		}
		if i == 0 || i == 2 {
			if err := privateRuntime(filepath.Dir(path), false); err != nil {
				return hold()
			}
		}
	}
	// Any old/new/torn/partial journal is a HOLD; this prototype never writes
	// or attempts recovery. Existence is checked without following a symlink.
	if _, err := os.Lstat(p.Legacy.Journal); !os.IsNotExist(err) {
		return hold()
	}
	present := func(path string) (bool, error) {
		st, err := os.Lstat(path)
		if os.IsNotExist(err) {
			return false, nil
		}
		if err != nil || !st.IsDir() || !runtimeOwner(st) || st.Mode().Perm() != 0700 {
			return false, errors.New("unconfirmed layout directory")
		}
		return true, nil
	}
	oldHome, e1 := present(p.Legacy.Home)
	oldShare, e2 := present(p.LegacyShare)
	newHome, e3 := present(p.Canonical.Home)
	newShare, e4 := present(p.CanonicalShare)
	if e1 != nil || e2 != nil || e3 != nil || e4 != nil || oldHome != oldShare || newHome != newShare || oldHome == newHome {
		return hold()
	}
	active, home, share, rt, log := "legacy", p.Legacy.Home, p.LegacyShare, p.LegacyRuntime, p.LegacyLog
	if newHome {
		active, home, share, rt, log = "canonical", p.Canonical.Home, p.CanonicalShare, p.CanonicalRuntime, p.CanonicalLog
	}
	if proof.Layout != active || !hexDigest(proof.Native) || fingerprint == nil {
		return hold()
	}
	if _, ok := proof.Files["home/config.json"]; !ok {
		return hold()
	}
	if _, ok := proof.Files["share/hardware-probe.sh"]; !ok {
		return hold()
	}
	// Injected synthetic evidence enumerates all recognized file paths. Unknown
	// files/empty directories are deliberately held rather than followed.
	allowedDirs := map[string]bool{"home": true, "share": true}
	for key, e := range proof.Files {
		if filepath.IsAbs(key) || filepath.Clean(key) != key || !hexDigest(e.SHA) ||
			e.Mode&^os.ModePerm != 0 || !(strings.HasPrefix(key, "home/") || strings.HasPrefix(key, "share/")) {
			return hold()
		}
		for d := filepath.Dir(key); d != "."; d = filepath.Dir(d) {
			allowedDirs[d] = true
		}
	}
	checked := map[string]bool{}
	for _, area := range []struct{ name, root string }{{"home", home}, {"share", share}} {
		err := filepath.WalkDir(area.root, func(path string, _ os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			rel, err := filepath.Rel(area.root, path)
			if err != nil {
				return err
			}
			key := filepath.Join(area.name, rel)
			st, err := os.Lstat(path)
			if err != nil || !runtimeOwner(st) {
				return errors.New("unconfirmed fixture path")
			}
			if st.IsDir() {
				if !allowedDirs[key] || st.Mode().Perm() != 0700 {
					return errors.New("unconfirmed fixture directory")
				}
				return nil
			}
			e, ok := proof.Files[key]
			stat, statOK := st.Sys().(*syscall.Stat_t)
			if !ok || !st.Mode().IsRegular() || !statOK || stat.Nlink != 1 || st.Mode().Perm() != e.Mode {
				return errors.New("unconfirmed fixture file")
			}
			digest, err := fileDigest(path)
			if err != nil || digest != e.SHA {
				return errors.New("unconfirmed fixture digest")
			}
			checked[key] = true
			return nil
		})
		if err != nil {
			return hold()
		}
	}
	if len(checked) != len(proof.Files) {
		return hold()
	}
	b, err := readPrivateConfig(filepath.Join(home, "config.json"))
	if err != nil {
		return hold()
	}
	var config map[string]json.RawMessage
	if err := json.Unmarshal(b, &config); err != nil || config == nil {
		return hold()
	}
	var fields []string
	for _, f := range []struct{ name, expected string }{{"runtime", rt}, {"log", log}} {
		raw, exists := config[f.name]
		if !exists {
			continue
		}
		var value string
		if err := json.Unmarshal(raw, &value); err != nil || value != f.expected {
			return hold()
		}
		if active == "legacy" {
			fields = append(fields, f.name)
		}
	}
	native, err := fingerprint()
	if err != nil || native != proof.Native {
		return hold()
	}
	if active == "canonical" {
		return layoutPlan{Mode: "noop"}, nil
	}
	return layoutPlan{
		Mode: "migrate", HomeFrom: p.Legacy.Home, HomeTo: p.Canonical.Home,
		ShareFrom: p.LegacyShare, ShareTo: p.CanonicalShare, ConfigFields: fields,
	}, nil
}
