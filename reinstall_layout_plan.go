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
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const layoutEvidenceSchema = 1
const (
	layoutInspectMaxFiles      = 64
	layoutInspectMaxEntries    = 128
	layoutInspectMaxDepth      = 4
	layoutInspectMaxFileBytes  = 16 << 20
	layoutInspectConfigMax     = 1 << 20
	layoutInspectMaxTotalBytes = 64 << 20
	layoutInspectDirBatch      = 16
)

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
	return inspectReinstallLayoutObserved(p, proof, fingerprint, nil)
}

func inspectReinstallLayoutObserved(p reinstallLayoutPaths, proof layoutPlanEvidence, fingerprint func() (string, error), observe func(string, string, os.FileInfo)) (layoutPlan, error) {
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
	// Validate the full proof budget before filesystem metadata or content.
	allowedDirs, err := validateLayoutEvidence(proof)
	if err != nil {
		return hold()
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
	// Both areas must complete a bounded metadata pass before any content
	// hashing. A bad later area cannot cause reads of earlier valid files.
	checked := make(map[string]bool, len(proof.Files))
	entries := 0
	var homeObserve, shareObserve func(string, os.FileInfo)
	if observe != nil {
		homeObserve = func(rel string, info os.FileInfo) { observe("home", rel, info) }
		shareObserve = func(rel string, info os.FileInfo) { observe("share", rel, info) }
	}
	homeArea, err := preflightLayoutAreaObserved("home", home, homeInfo, proof.Files, allowedDirs, checked, &entries, homeObserve)
	if err != nil {
		return hold()
	}
	defer homeArea.root.Close()
	shareArea, err := preflightLayoutAreaObserved("share", share, shareInfo, proof.Files, allowedDirs, checked, &entries, shareObserve)
	if err != nil {
		return hold()
	}
	defer shareArea.root.Close()
	if len(checked) != len(proof.Files) || entries != len(proof.Files)+len(allowedDirs) {
		return hold()
	}
	config, err := readLayoutArea(homeArea)
	if err != nil {
		return hold()
	}
	if _, err := readLayoutArea(shareArea); err != nil {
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
	if observe != nil {
		for _, f := range homeArea.files {
			observe("home", f.rel, f.info)
		}
		for _, f := range shareArea.files {
			observe("share", f.rel, f.info)
		}
	}
	if active == "canonical" {
		return layoutPlan{Mode: "noop"}, nil
	}
	return layoutPlan{
		Mode: "migrate", HomeFrom: p.Legacy.Home, HomeTo: p.Canonical.Home,
		ShareFrom: p.LegacyShare, ShareTo: p.CanonicalShare, ConfigFields: fields,
	}, nil
}

// validateLayoutEvidence is metadata-only. The ceilings are conservative
// experiment policy, not measured router capacity. Oversized evidence HOLDs
// in full; it is never truncated or silently omitted.
func validateLayoutEvidence(proof layoutPlanEvidence) (map[string]bool, error) {
	bad := errors.New("layout evidence exceeds supported bounds or is incomplete")
	if proof.Schema != layoutEvidenceSchema || len(proof.Files) < 2 || len(proof.Files) > layoutInspectMaxFiles {
		return nil, bad
	}
	if _, ok := proof.Files["home/config.json"]; !ok {
		return nil, bad
	}
	if _, ok := proof.Files["share/hardware-probe.sh"]; !ok {
		return nil, bad
	}
	dirs := map[string]bool{"home": true, "share": true}
	var total int64
	for key, e := range proof.Files {
		if filepath.IsAbs(key) || filepath.Clean(key) != key || !hexDigest(e.SHA) ||
			e.Mode&^os.ModePerm != 0 || e.Size < 0 || e.Size > layoutInspectMaxFileBytes ||
			!(strings.HasPrefix(key, "home/") || strings.HasPrefix(key, "share/")) ||
			strings.Count(key, string(os.PathSeparator)) > layoutInspectMaxDepth ||
			(key == "home/config.json" && e.Size > layoutInspectConfigMax) {
			return nil, bad
		}
		// Subtraction before addition prevents overflow even for maliciously
		// large receipt values; a rejected proof does not open any file.
		if total > layoutInspectMaxTotalBytes-e.Size {
			return nil, bad
		}
		total += e.Size
		for d := filepath.Dir(key); d != "."; d = filepath.Dir(d) {
			dirs[d] = true
			if len(proof.Files)+len(dirs) > layoutInspectMaxEntries {
				return nil, bad
			}
		}
	}
	// A receipt path cannot be both a file and an expected directory.
	for key := range proof.Files {
		if dirs[key] {
			return nil, bad
		}
	}
	return dirs, nil
}

func layoutPrivateDir(st os.FileInfo) bool {
	return st != nil && st.IsDir() && runtimeOwner(st) && st.Mode().Perm() == 0700
}

func layoutSameDevice(a, b os.FileInfo) bool {
	as, aok := a.Sys().(*syscall.Stat_t)
	bs, bok := b.Sys().(*syscall.Stat_t)
	return aok && bok && as.Dev == bs.Dev
}

type layoutPendingFile struct {
	rel    string
	info   os.FileInfo
	e      layoutFileEvidence
	config bool
}

type layoutAreaInspection struct {
	root  *os.Root
	path  string
	start os.FileInfo
	files []layoutPendingFile
}

// Open a rooted read-only view and verify only metadata first. ReadDir uses
// small batches rather than loading an arbitrary directory into memory.
// Neither area hashes file contents until both metadata passes succeed.
func preflightLayoutArea(area, path string, start os.FileInfo, evidence map[string]layoutFileEvidence, allowedDirs, checked map[string]bool, entries *int) (*layoutAreaInspection, error) {
	return preflightLayoutAreaObserved(area, path, start, evidence, allowedDirs, checked, entries, nil)
}

func preflightLayoutAreaObserved(area, path string, start os.FileInfo, evidence map[string]layoutFileEvidence, allowedDirs, checked map[string]bool, entries *int, observeDir func(string, os.FileInfo)) (*layoutAreaInspection, error) {
	bad := errors.New("unconfirmed layout area")
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			root.Close()
		}
	}()
	// The root traversal below verifies the opened directory descriptor
	// against the initial Lstat, including its modification time.
	st := start
	if !layoutPrivateDir(st) || *entries >= layoutInspectMaxEntries {
		return nil, bad
	}
	fileCount := 0
	prefix := area + string(os.PathSeparator)
	for key := range evidence {
		if strings.HasPrefix(key, prefix) {
			fileCount++
		}
	}
	a := &layoutAreaInspection{root: root, path: path, start: start, files: make([]layoutPendingFile, 0, fileCount)}
	(*entries)++ // count the area root itself
	var scan func(string, os.FileInfo, int) error
	scan = func(rel string, info os.FileInfo, depth int) error {
		fd, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_DIRECTORY, 0)
		if err != nil {
			return err
		}
		defer fd.Close()
		opened, err := fd.Stat()
		if err != nil || !layoutPrivateDir(opened) || !layoutSameDevice(st, opened) || !os.SameFile(info, opened) ||
			!info.ModTime().Equal(opened.ModTime()) {
			return bad
		}
		for {
			n := min(layoutInspectDirBatch, layoutInspectMaxEntries-*entries+1)
			dirEntries, readErr := fd.ReadDir(n)
			if readErr != nil && readErr != io.EOF {
				return readErr
			}
			for _, entry := range dirEntries {
				if *entries >= layoutInspectMaxEntries || depth+1 > layoutInspectMaxDepth {
					return bad
				}
				(*entries)++
				child := filepath.Join(rel, entry.Name())
				key := filepath.Join(area, child)
				ci, err := root.Lstat(child)
				if err != nil || !runtimeOwner(ci) || !layoutSameDevice(st, ci) {
					return bad
				}
				if ci.IsDir() {
					if !allowedDirs[key] || !layoutPrivateDir(ci) {
						return bad
					}
					if err := scan(child, ci, depth+1); err != nil {
						return err
					}
					continue
				}
				e, known := evidence[key]
				if !known || checked[key] || !layoutFileMatches(ci, e) ||
					(area == "home" && !privateRuntimeOwner(ci)) || (area == "share" && ci.Mode().Perm()&0022 != 0) {
					return bad
				}
				// Only bounded metadata is kept. No open file descriptor or
				// content buffer is accumulated here.
				a.files = append(a.files, layoutPendingFile{child, ci, e, key == "home/config.json"})
				checked[key] = true
			}
			if readErr == io.EOF {
				break
			}
			if len(dirEntries) == 0 {
				return bad
			}
		}
		end, err := fd.Stat()
		if err != nil || !layoutPrivateDir(end) || !os.SameFile(opened, end) || !opened.ModTime().Equal(end.ModTime()) {
			return bad
		}
		atPath, err := root.Lstat(rel)
		if err != nil || !layoutPrivateDir(atPath) || !os.SameFile(end, atPath) || !end.ModTime().Equal(atPath.ModTime()) {
			return bad
		}
		if observeDir != nil {
			observeDir(rel, atPath)
		}
		return nil
	}
	if err := scan(".", st, 0); err != nil {
		return nil, err
	}
	if !layoutAreaStillMatches(a) {
		return nil, bad
	}
	ok = true
	return a, nil
}

func layoutAreaStillMatches(a *layoutAreaInspection) bool {
	end, err := os.Lstat(a.path)
	return err == nil && layoutPrivateDir(end) && os.SameFile(a.start, end) && a.start.ModTime().Equal(end.ModTime())
}

// The bounded evidence and both metadata passes have succeeded. Each read is
// still streamed and checked against descriptor identity, expected size and
// digest. Only the single bounded config value is buffered.
func readLayoutArea(a *layoutAreaInspection) ([]byte, error) {
	bad := errors.New("unconfirmed layout content")
	if !layoutAreaStillMatches(a) {
		return nil, bad
	}
	var config []byte
	for _, f := range a.files {
		data, err := inspectLayoutFile(a.root, f.rel, f.info, f.e, f.config)
		if err != nil {
			return nil, err
		}
		if f.config {
			config = data
		}
	}
	if !layoutAreaStillMatches(a) {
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
// Both callers validate the initial rooted FileInfo as a regular, owned file
// before opening. Recheck descriptor/path identity and metadata around read.
func withVerifiedLayoutFile(root *os.Root, rel string, start os.FileInfo, e layoutFileEvidence, read func(*os.File) error) error {
	bad := errors.New("unconfirmed layout file")
	f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !layoutFileMatches(st, e) || !os.SameFile(start, st) || !start.ModTime().Equal(st.ModTime()) {
		return bad
	}
	if err := read(f); err != nil {
		return err
	}
	end, err := f.Stat()
	if err != nil || !layoutFileMatches(end, e) || !os.SameFile(st, end) || !st.ModTime().Equal(end.ModTime()) {
		return bad
	}
	atPath, err := root.Lstat(rel)
	if err != nil || !layoutFileMatches(atPath, e) || !os.SameFile(end, atPath) || !end.ModTime().Equal(atPath.ModTime()) {
		return bad
	}
	return nil
}

func inspectLayoutFile(root *os.Root, rel string, start os.FileInfo, e layoutFileEvidence, config bool) ([]byte, error) {
	var result []byte
	err := withVerifiedLayoutFile(root, rel, start, e, func(f *os.File) error {
		h := sha256.New()
		var b bytes.Buffer
		var writer io.Writer = h
		if config {
			writer = io.MultiWriter(h, &b)
		}
		n, err := io.Copy(writer, io.LimitReader(f, e.Size+1))
		if err != nil || n != e.Size || fmt.Sprintf("%x", h.Sum(nil)) != e.SHA {
			return errors.New("unconfirmed layout file")
		}
		result = b.Bytes()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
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
