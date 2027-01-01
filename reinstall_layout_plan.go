package main

// Read-only layout inspection. All locations, expected evidence and the
// fingerprint callback are explicit inputs. There is deliberately no CLI or
// production caller: this helper neither establishes real-world ownership nor
// authorizes a subsequent write, stop, rename or journal recovery.
import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const layoutEvidenceSchema = 1
const layoutInspectConfigMax = 1 << 20

type reinstallLayoutPaths struct {
	Legacy, Canonical               reinstallPaths
	LegacyShare, CanonicalShare     string
	LegacyRuntime, CanonicalRuntime string
	LegacyLog, CanonicalLog         string
}

type layoutFileEvidence struct {
	SHA  string
	Mode os.FileMode
	Size int64
}

type layoutPlanEvidence struct {
	Schema         int
	Layout, Native string
	Files          map[string]layoutFileEvidence
}

type layoutPlan struct {
	Mode               string
	HomeFrom, HomeTo   string
	ShareFrom, ShareTo string
	ConfigFields       []string
}

func inspectReinstallLayout(p reinstallLayoutPaths, proof layoutPlanEvidence, fingerprint func() (string, error)) (layoutPlan, error) {
	hold := func() (layoutPlan, error) {
		return layoutPlan{}, errors.New("расположение VWARD не подтверждено; изменения не выполнялись")
	}
	// The initial stage only inspects separately named sibling layouts.
	// Runtime/log parameters are strings and are never opened.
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
	// Any legacy/new/torn/partial journal is a HOLD; this helper does not
	// decode or recover it. Future generation must retain structural
	// incompatibility with old recovery, not just an unknown JSON key.
	if _, err := os.Lstat(p.Legacy.Journal); !os.IsNotExist(err) {
		return hold()
	}
	present := func(path string) (os.FileInfo, error) {
		st, err := os.Lstat(path)
		if os.IsNotExist(err) {
			return nil, nil
		}
		parent, parentErr := os.Lstat(filepath.Dir(path))
		if err != nil || parentErr != nil || !layoutPrivateDir(st) || !layoutSameDevice(st, parent) {
			return nil, errors.New("unconfirmed layout directory")
		}
		return st, nil
	}
	oldHome, e1 := present(p.Legacy.Home)
	oldShare, e2 := present(p.LegacyShare)
	newHome, e3 := present(p.Canonical.Home)
	newShare, e4 := present(p.CanonicalShare)
	if e1 != nil || e2 != nil || e3 != nil || (oldHome == nil) != (oldShare == nil) ||
		(newHome == nil) != (newShare == nil) || (oldHome == nil) == (newHome == nil) || e4 != nil {
		return hold()
	}
	active, home, share, rt, log := "legacy", p.Legacy.Home, p.LegacyShare, p.LegacyRuntime, p.LegacyLog
	homeInfo, shareInfo := oldHome, oldShare
	if newHome != nil {
		active, home, share, rt, log = "canonical", p.Canonical.Home, p.CanonicalShare, p.CanonicalRuntime, p.CanonicalLog
		homeInfo, shareInfo = newHome, newShare
	}
	if os.SameFile(homeInfo, shareInfo) || proof.Schema != layoutEvidenceSchema || proof.Layout != active ||
		!hexDigest(proof.Native) || fingerprint == nil {
		return hold()
	}
	if _, ok := proof.Files["home/config.json"]; !ok {
		return hold()
	}
	if _, ok := proof.Files["share/hardware-probe.sh"]; !ok {
		return hold()
	}
	// Evidence enumerates recognized file paths. Unknown files or directories
	// are held, not followed, adopted, copied or omitted.
	allowedDirs := map[string]bool{"home": true, "share": true}
	for key, e := range proof.Files {
		if filepath.IsAbs(key) || filepath.Clean(key) != key || !hexDigest(e.SHA) ||
			e.Mode&^os.ModePerm != 0 || e.Size < 0 || e.Size == 1<<63-1 ||
			!(strings.HasPrefix(key, "home/") || strings.HasPrefix(key, "share/")) {
			return hold()
		}
		for d := filepath.Dir(key); d != "."; d = filepath.Dir(d) {
			allowedDirs[d] = true
		}
	}
	checked := map[string]bool{}
	config, err := inspectLayoutArea("home", home, homeInfo, proof.Files, allowedDirs, checked)
	if err != nil {
		return hold()
	}
	if _, err := inspectLayoutArea("share", share, shareInfo, proof.Files, allowedDirs, checked); err != nil ||
		len(checked) != len(proof.Files) {
		return hold()
	}
	fields, err := layoutConfigFields(config, rt, log, active == "legacy")
	if err != nil {
		return hold()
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

func layoutPrivateDir(st os.FileInfo) bool {
	return st != nil && st.IsDir() && runtimeOwner(st) && st.Mode().Perm() == 0700
}

func layoutSameDevice(a, b os.FileInfo) bool {
	as, aok := a.Sys().(*syscall.Stat_t)
	bs, bok := b.Sys().(*syscall.Stat_t)
	return aok && bok && as.Dev == bs.Dev
}

// Root confines traversal to the inspected area even if an intermediate
// path changes. We also check the original root identity/mode, reject links,
// unexpected types/devices and compare descriptor/path identity before and
// after hashing. This is read-only inspection, not authorization against
// concurrent privileged changes during a future transaction.
func inspectLayoutArea(area, path string, start os.FileInfo, evidence map[string]layoutFileEvidence, allowedDirs, checked map[string]bool) ([]byte, error) {
	bad := errors.New("unconfirmed layout area")
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	st, err := root.Stat(".")
	if err != nil || !layoutPrivateDir(st) || !os.SameFile(start, st) {
		return nil, bad
	}
	var config []byte
	err = fs.WalkDir(root.FS(), ".", func(rel string, _ fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		key := filepath.Join(area, rel)
		info, err := root.Lstat(rel)
		if err != nil || !runtimeOwner(info) || !layoutSameDevice(st, info) {
			return bad
		}
		if info.IsDir() {
			if !allowedDirs[key] || !layoutPrivateDir(info) {
				return bad
			}
			return nil
		}
		e, ok := evidence[key]
		if !ok || !layoutFileMatches(info, e) ||
			(area == "home" && !privateRuntimeOwner(info)) || (area == "share" && info.Mode().Perm()&0022 != 0) {
			return bad
		}
		wantConfig := key == "home/config.json"
		if wantConfig && e.Size > layoutInspectConfigMax {
			return bad
		}
		data, err := inspectLayoutFile(root, rel, info, e, wantConfig)
		if err != nil {
			return err
		}
		if wantConfig {
			config = data
		}
		checked[key] = true
		return nil
	})
	if err != nil {
		return nil, err
	}
	end, err := os.Lstat(path)
	if err != nil || !layoutPrivateDir(end) || !os.SameFile(start, end) {
		return nil, bad
	}
	return config, nil
}

func layoutFileMatches(st os.FileInfo, e layoutFileEvidence) bool {
	stat, ok := st.Sys().(*syscall.Stat_t)
	return st.Mode().IsRegular() && runtimeOwner(st) && ok && stat.Nlink == 1 &&
		st.Mode().Perm() == e.Mode && st.Size() == e.Size
}

// Open the verified relative file without a final symlink or blocking on a
// substitute FIFO. Inspect the descriptor before reading any bytes.
func inspectLayoutFile(root *os.Root, rel string, start os.FileInfo, e layoutFileEvidence, config bool) ([]byte, error) {
	bad := errors.New("unconfirmed layout file")
	f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !layoutFileMatches(st, e) || !os.SameFile(start, st) || !start.ModTime().Equal(st.ModTime()) {
		return nil, bad
	}
	h := sha256.New()
	var b bytes.Buffer
	var writer io.Writer = h
	if config {
		writer = io.MultiWriter(h, &b)
	}
	n, err := io.Copy(writer, io.LimitReader(f, e.Size+1))
	if err != nil || n != e.Size || fmt.Sprintf("%x", h.Sum(nil)) != e.SHA {
		return nil, bad
	}
	end, err := f.Stat()
	if err != nil || !layoutFileMatches(end, e) || !os.SameFile(st, end) || !st.ModTime().Equal(end.ModTime()) {
		return nil, bad
	}
	atPath, err := root.Lstat(rel)
	if err != nil || !layoutFileMatches(atPath, e) || !os.SameFile(end, atPath) || !end.ModTime().Equal(atPath.ModTime()) {
		return nil, bad
	}
	return b.Bytes(), nil
}

// The existing configuration is a flat JSON object. Preserve opaque other
// fields but reject duplicate/case-ambiguous top-level names, noncanonical
// spelling of path fields, reserved unknown layout schema and trailing JSON.
func layoutConfigFields(b []byte, rt, log string, legacy bool) ([]string, error) {
	bad := errors.New("ambiguous layout configuration")
	d := json.NewDecoder(bytes.NewReader(b))
	tok, err := d.Token()
	if err != nil || tok != json.Delim('{') {
		return nil, bad
	}
	config := map[string]json.RawMessage{}
	seen := map[string]bool{}
	for d.More() {
		tok, err := d.Token()
		key, ok := tok.(string)
		if err != nil || !ok {
			return nil, bad
		}
		fold := strings.ToLower(key)
		if seen[fold] || fold == "layout_schema" || (fold == "runtime" || fold == "log") && key != fold {
			return nil, bad
		}
		seen[fold] = true
		var raw json.RawMessage
		if err := d.Decode(&raw); err != nil {
			return nil, bad
		}
		config[key] = raw
	}
	tok, err = d.Token()
	if err != nil || tok != json.Delim('}') {
		return nil, bad
	}
	var extra json.RawMessage
	if err := d.Decode(&extra); err != io.EOF {
		return nil, bad
	}
	var fields []string
	for _, f := range []struct{ name, expected string }{{"runtime", rt}, {"log", log}} {
		raw, exists := config[f.name]
		if !exists {
			continue
		}
		var value string
		if err := json.Unmarshal(raw, &value); err != nil || value != f.expected {
			return nil, bad
		}
		if legacy {
			fields = append(fields, f.name)
		}
	}
	return fields, nil
}
