package main

// Unwired, read-only gate for explicitly supplied lab evidence. The caller
// must independently establish manifest and inventory provenance; this helper
// neither provides that trust source nor authorizes a write or real device.
import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
)

type layoutAuthorityManifest struct {
	Version, PackageID, Source, Mode string
	Files                            map[string]layoutFileEvidence
}

type layoutAuthorityInputs struct {
	Paths              reinstallLayoutPaths
	ArtifactRoot       string
	Manifest           layoutAuthorityManifest
	Inventory, Receipt layoutPlanEvidence
}

// These fields are injected observations, not the actual lifecycle lock.
// Unknown, incomplete, or changed guard readback is HOLD.
type layoutAuthorityGuard struct {
	LockConfirmed, LifecycleClear, ComponentsConfirmed bool
}

type layoutAuthoritySnapshot struct {
	Plan     layoutPlan
	pin      [32]byte
	metadata map[string]os.FileInfo
}

func layoutAuthorityGuardClear(g layoutAuthorityGuard) bool {
	return g.LockConfirmed && g.LifecycleClear && g.ComponentsConfirmed
}

func prepareLayoutAuthority(in layoutAuthorityInputs, guard func() (layoutAuthorityGuard, error), fingerprint func() (string, error)) (layoutAuthoritySnapshot, error) {
	var zero layoutAuthoritySnapshot
	bad := errors.New("unconfirmed layout authority evidence")
	if guard == nil || fingerprint == nil || !reflect.DeepEqual(in.Inventory, in.Receipt) {
		return zero, bad
	}
	initial, err := guard()
	if err != nil || !layoutAuthorityGuardClear(initial) {
		return zero, bad
	}
	if _, err := validateLayoutEvidence(in.Inventory); err != nil {
		return zero, err
	}
	m := in.Manifest
	if m.Version != "1.0.27" || len(m.Source) != 40 || !validComponentMode(m.Mode) {
		return zero, bad
	}
	if _, err := hex.DecodeString(m.Source); err != nil {
		return zero, bad
	}
	switch m.PackageID {
	case "mipsle-softfloat", "mips-softfloat", "arm64":
	default:
		return zero, bad
	}
	// The separate pinned manifest covers regular release artifacts. Bounds
	// are not the persistent-data limits: existing Xray builds exceed 16 MiB.
	names := []string{"artifact/vward", "artifact/init", "artifact/hardware-probe.sh"}
	marker := "-\n"
	if m.Mode != "ads" {
		names = append(names, "artifact/xray")
		marker = m.Files["artifact/xray"].SHA + "\n"
	}
	if len(m.Files) != len(names) {
		return zero, bad
	}
	var total int64
	for _, name := range names {
		e, ok := m.Files[name]
		if !ok || !hexDigest(e.SHA) || e.Mode != 0755 || e.Size <= 0 || e.Size > 64<<20 ||
			total > (128<<20)-e.Size {
			return zero, bad
		}
		total += e.Size
	}
	// Old install-owned alone only confirms Xray (or ADS-only marker).
	// Match its expected contents against independently pinned Xray identity.
	owner, ok := in.Inventory.Files["home/install-owned"]
	if !ok || owner.Mode != 0600 || owner.Size != int64(len(marker)) ||
		owner.SHA != fmt.Sprintf("%x", sha256.Sum256([]byte(marker))) {
		return zero, bad
	}
	probe, ok := in.Inventory.Files["share/hardware-probe.sh"]
	if !ok || probe != m.Files["artifact/hardware-probe.sh"] {
		return zero, bad
	}
	dir := in.ArtifactRoot
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return zero, bad
	}
	for _, path := range []string{in.Paths.Legacy.Home, in.Paths.Canonical.Home, in.Paths.LegacyShare, in.Paths.CanonicalShare,
		in.Paths.Legacy.Journal, in.Paths.Canonical.Journal, in.Paths.LegacyRuntime, in.Paths.CanonicalRuntime, in.Paths.LegacyLog, in.Paths.CanonicalLog} {
		if path == dir || strings.HasPrefix(path, dir+string(os.PathSeparator)) || strings.HasPrefix(dir, path+string(os.PathSeparator)) {
			return zero, bad
		}
	}
	st, err := os.Lstat(dir)
	if err != nil || !layoutPrivateDir(st) {
		return zero, bad
	}
	metadata := make(map[string]os.FileInfo)
	observe := func(area, rel string, info os.FileInfo) {
		metadata[filepath.Join(area, rel)] = info
	}
	checked := make(map[string]bool, len(m.Files))
	entries := 0
	artifact, err := preflightLayoutAreaObserved("artifact", dir, st, m.Files, map[string]bool{"artifact": true}, checked, &entries,
		func(rel string, info os.FileInfo) { observe("artifact", rel, info) })
	if err != nil {
		return zero, err
	}
	defer artifact.root.Close()
	if len(checked) != len(m.Files) || entries != len(m.Files)+1 {
		return zero, bad
	}
	if _, err := readLayoutArea(artifact); err != nil {
		return zero, err
	}
	for _, f := range artifact.files {
		observe("artifact", f.rel, f.info)
	}
	plan, err := inspectReinstallLayoutObserved(in.Paths, in.Inventory, fingerprint, observe)
	if err != nil {
		return zero, err
	}
	final, err := guard()
	if err != nil || final != initial || !layoutAreaStillMatches(artifact) {
		return zero, bad
	}
	// Copy the complete trusted input into a deterministic digest; do not
	// retain caller-owned map aliases. This is snapshot equality, not a MAC.
	b, err := json.Marshal(in)
	if err != nil {
		return zero, err
	}
	return layoutAuthoritySnapshot{Plan: plan, pin: sha256.Sum256(b), metadata: metadata}, nil
}

// Call only after a new successful observation, under the same externally
// confirmed lifecycle lock. Equality detects drift between two snapshots;
// it does not exclude subsequent or restored concurrent changes.
func sameLayoutAuthority(a, b layoutAuthoritySnapshot) bool {
	if len(a.metadata) == 0 || len(a.metadata) != len(b.metadata) || a.pin != b.pin || !reflect.DeepEqual(a.Plan, b.Plan) {
		return false
	}
	for name, x := range a.metadata {
		y, ok := b.metadata[name]
		if !ok || !os.SameFile(x, y) || x.Mode() != y.Mode() || x.Size() != y.Size() || !x.ModTime().Equal(y.ModTime()) {
			return false
		}
	}
	return true
}
