package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"vward/internal/labidentity"
)

const labStageLimit = 64 * 1024

// The fixture is deliberately not installable. PACKAGE-ID, SHA256SUMS and the
// manifest row reuse the existing 1.0.27 conventions, not a package parser.
// All archive paths are fixed marker names; nothing is extracted or executed.
type labStageMarker struct {
	name string
	body string
	kind byte
}

func labStageMarkers(id string, mode labidentity.Mode) ([]labStageMarker, bool) {
	switch id {
	case "mipsle-softfloat", "mips-softfloat", "arm64":
	default:
		return nil, false
	}
	// These are lexical model values only. They are never used as filesystem
	// paths, bound ports, or actual resource ownership claims.
	req := labidentity.Request{
		FixtureRoot: "/tmp/vward-lab-test-stage",
		RunID:       "marker",
		Mode:        mode,
	}
	if mode == labidentity.All || mode == labidentity.VPN {
		req.ProbePort = 20001
	}
	if mode == labidentity.All || mode == labidentity.ADS {
		req.ADSPorts = [4]uint16{20002, 20003, 20004, 20005}
	}
	plan, err := labidentity.Build(req)
	if err != nil || labidentity.Check(plan, labidentity.Snapshot{Complete: true}).Status != labidentity.ModelClear {
		return nil, false
	}
	markers := []labStageMarker{
		{"COMPONENT-INTENT", string(mode) + "\n", tar.TypeReg},
		{"LAB-NOT-RELEASE", "LAB / NOT RELEASE\nsynthetic marker fixture only\n", tar.TypeReg},
		{"PACKAGE-ID", id + "\n", tar.TypeReg},
	}
	var sums strings.Builder
	for _, m := range markers {
		fmt.Fprintf(&sums, "%x  %s\n", sha256.Sum256([]byte(m.body)), m.name)
	}
	// SHA256SUMS never hashes itself. The four names are already sorted.
	return append(markers, labStageMarker{"SHA256SUMS", sums.String(), tar.TypeReg}), true
}

// Fixed marker inputs only, including deliberately malformed test cases.
// This writes to an in-memory buffer, not a package destination.
func labStageArchive(t testing.TB, markers []labStageMarker) []byte {
	t.Helper()
	if len(markers) > 5 {
		t.Fatal("fixture marker limit")
	}
	var buf bytes.Buffer
	z := gzip.NewWriter(&buf)
	z.Header.OS = 255
	tw := tar.NewWriter(z)
	for _, m := range markers {
		switch m.name {
		case "COMPONENT-INTENT", "LAB-NOT-RELEASE", "PACKAGE-ID", "SHA256SUMS", "EXTRA-MARKER":
		default:
			t.Fatal("unsupported fixture name")
		}
		if len(m.body) > 1024 {
			t.Fatal("fixture marker too big")
		}
		if err := tw.WriteHeader(&tar.Header{
			Name: m.name, Mode: 0600, Size: int64(len(m.body)),
			Typeflag: m.kind, ModTime: time.Unix(0, 0).UTC(), Format: tar.FormatUSTAR,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(tw, m.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if buf.Len() > labStageLimit {
		t.Fatal("fixture archive limit")
	}
	return buf.Bytes()
}

// For this marker fixture only, unpacked bytes means the sum of regular
// marker payload lengths including SHA256SUMS, not tar headers/padding or
// actual installer disk usage. Exactly one part is represented.
func labStageUnpacked(markers []labStageMarker) int {
	n := 0
	for _, m := range markers {
		n += len(m.body)
	}
	return n
}

func labStageRow(id string, archive []byte, markers []labStageMarker) string {
	return fmt.Sprintf("%s\t%x\t%d\t%d\t1\n",
		id, sha256.Sum256(archive), len(archive), labStageUnpacked(markers))
}

func labStageBuild(t testing.TB, id string, mode labidentity.Mode) ([]labStageMarker, []byte, string) {
	t.Helper()
	markers, ok := labStageMarkers(id, mode)
	if !ok {
		t.Fatal("invalid fixture identity")
	}
	archive := labStageArchive(t, markers)
	return markers, archive, labStageRow(id, archive, markers)
}

// labStageMatches is a test assertion on known marker bytes only. No
// filesystem writes, extraction, executable parsing or general-purpose
// package checking happen here. Both compressed and expanded bytes are
// bounded; expected names, order, metadata and content must match exactly.
func labStageMatches(id string, mode labidentity.Mode, archive []byte, row string) bool {
	markers, ok := labStageMarkers(id, mode)
	if !ok || len(archive) == 0 || len(archive) > labStageLimit || len(row) > 256 {
		return false
	}
	if row != labStageRow(id, archive, markers) {
		return false
	}
	source := bytes.NewReader(archive)
	z, err := gzip.NewReader(source)
	if err != nil {
		return false
	}
	defer z.Close()
	z.Multistream(false)
	if !z.ModTime.IsZero() || z.OS != 255 || z.Name != "" || z.Comment != "" || len(z.Extra) != 0 {
		return false
	}
	raw, err := io.ReadAll(io.LimitReader(z, labStageLimit+1))
	if err != nil || len(raw) > labStageLimit || source.Len() != 0 {
		return false
	}
	reader := bytes.NewReader(raw)
	tr := tar.NewReader(reader)
	for _, m := range markers {
		h, err := tr.Next()
		if err != nil || h.Name != m.name || h.Typeflag != tar.TypeReg ||
			h.Mode != 0600 || h.Size != int64(len(m.body)) ||
			!h.ModTime.Equal(time.Unix(0, 0)) ||
			!h.AccessTime.IsZero() || !h.ChangeTime.IsZero() ||
			h.Uid != 0 || h.Gid != 0 || h.Uname != "" || h.Gname != "" ||
			h.Linkname != "" || h.Devmajor != 0 || h.Devminor != 0 ||
			h.Format != tar.FormatUSTAR || len(h.PAXRecords) != 0 || len(h.Xattrs) != 0 {
			return false
		}
		body, err := io.ReadAll(tr)
		if err != nil || string(body) != m.body {
			return false
		}
	}
	_, err = tr.Next()
	return err == io.EOF && reader.Len() == 0
}

func TestLabStageManifestConvention(t *testing.T) {
	for _, id := range []string{"mipsle-softfloat", "mips-softfloat", "arm64"} {
		for _, mode := range []labidentity.Mode{labidentity.All, labidentity.VPN, labidentity.ADS} {
			t.Run(id+"/"+string(mode), func(t *testing.T) {
				m, archive, row := labStageBuild(t, id, mode)
				fields := strings.Split(strings.TrimSuffix(row, "\n"), "\t")
				if len(fields) != 5 || fields[0] != id || fields[1] != fmt.Sprintf("%x", sha256.Sum256(archive)) ||
					fields[2] != strconv.Itoa(len(archive)) || fields[3] != strconv.Itoa(labStageUnpacked(m)) || fields[4] != "1" {
					t.Fatal("unexpected five-field manifest convention")
				}
				if !labStageMatches(id, mode, archive, row) {
					t.Fatal("canonical marker fixture refused")
				}
				if m[0].body != string(mode)+"\n" || m[1].name != "LAB-NOT-RELEASE" || m[2].body != id+"\n" ||
					m[3].name != "SHA256SUMS" || strings.Contains(m[3].body, "SHA256SUMS") {
					t.Fatal("incorrect marker-only contents")
				}
				lines := strings.Split(strings.TrimSuffix(m[3].body, "\n"), "\n")
				if len(lines) != 3 {
					t.Fatal("wrong checksum marker count")
				}
				for i, line := range lines {
					want := fmt.Sprintf("%x  %s", sha256.Sum256([]byte(m[i].body)), m[i].name)
					if line != want {
						t.Fatal("marker SHA256SUMS mismatch")
					}
				}
				t.Logf("LAB / NOT RELEASE: id=%s mode=%s archive-bytes=%d fixture-payload-bytes=%d sha256=%s parts=1", id, mode, len(archive), labStageUnpacked(m), fields[1])
			})
		}
	}
}

func TestLabStageDeterminism(t *testing.T) {
	seen := make(map[[32]byte]bool)
	for _, id := range []string{"mipsle-softfloat", "mips-softfloat", "arm64"} {
		for _, mode := range []labidentity.Mode{labidentity.All, labidentity.VPN, labidentity.ADS} {
			m, archive, row := labStageBuild(t, id, mode)
			digest := sha256.Sum256(archive)
			if seen[digest] {
				t.Fatal("different fixture identity has same digest")
			}
			seen[digest] = true
			for i := 0; i < 3; i++ {
				m2, a2, row2 := labStageBuild(t, id, mode)
				if !reflect.DeepEqual(m, m2) || !bytes.Equal(archive, a2) || row != row2 || sha256.Sum256(a2) != digest {
					t.Fatal("fixture bytes or metadata are not deterministic")
				}
			}
		}
	}
}

func TestLabStageRejectsMismatch(t *testing.T) {
	const id = "mipsle-softfloat"
	const mode = labidentity.All
	m, archive, row := labStageBuild(t, id, mode)
	if !labStageMatches(id, mode, archive, row) {
		t.Fatal("baseline fixture refused")
	}
	refuse := func(t *testing.T, data []byte, manifest string) {
		t.Helper()
		if labStageMatches(id, mode, data, manifest) {
			t.Fatal("inconsistent marker fixture accepted")
		}
	}
	fields := strings.Split(strings.TrimSuffix(row, "\n"), "\t")
	for _, tc := range []struct {
		index int
		value string
	}{
		{0, "arm64"}, {1, strings.Repeat("0", 64)}, {1, "invalid"},
		{2, strconv.Itoa(len(archive)+1)}, {3, strconv.Itoa(labStageUnpacked(m)+1)}, {4, "2"},
	} {
		f := append([]string(nil), fields...)
		f[tc.index] = tc.value
		refuse(t, archive, strings.Join(f, "\t")+"\n")
	}
	_, other, otherRow := labStageBuild(t, "arm64", mode)
	for _, bad := range []string{"", row + row, row + otherRow, strings.Join(fields[:4], "\t")+"\n", strings.TrimSuffix(row, "\n")+"\textra\n"} {
		refuse(t, archive, bad)
	}
	refuse(t, other, otherRow)
	if labStageMatches("unsupported", mode, archive, row) ||
		labStageMatches(id, labidentity.Mode("unsupported"), archive, row) {
		t.Fatal("unsupported fixture identity accepted")
	}
	tampered := append([]byte(nil), archive...)
	tampered[len(tampered)/2] ^= 1
	refuse(t, tampered, row)
	refuse(t, archive[:len(archive)-1], labStageRow(id, archive[:len(archive)-1], m))
	oversize := make([]byte, labStageLimit+1)
	refuse(t, oversize, labStageRow(id, oversize, m))
	trailing := append(append([]byte(nil), archive...), archive...)
	refuse(t, trailing, labStageRow(id, trailing, m))

	for _, name := range []string{"invalid-marker", "wrong-id", "invalid-sums", "duplicate", "missing", "extra", "type", "order"} {
		t.Run(name, func(t *testing.T) {
			bad := append([]labStageMarker(nil), m...)
			switch name {
			case "invalid-marker":
				bad[0].body = "vpn\n"
			case "wrong-id":
				bad[2].body = "arm64\n"
			case "invalid-sums":
				bad[3].body = strings.Repeat("0", len(m[3].body))
			case "duplicate":
				bad = append(bad, m[0])
			case "missing":
				bad = bad[:len(bad)-1]
			case "extra":
				bad = append(bad, labStageMarker{"EXTRA-MARKER", "extra marker\n", tar.TypeReg})
			case "type":
				bad[0].body, bad[0].kind = "", tar.TypeDir
			case "order":
				bad[0], bad[1] = bad[1], bad[0]
			}
			data := labStageArchive(t, bad)
			// Bind the altered archive digest and size in a fresh row, but
			// retain the declared expected fixture payload bytes. This makes
			// the entry checks, not just outer digest validation, refuse it.
			refuse(t, data, labStageRow(id, data, m))
		})
	}
}

func TestLabStageNoReleaseArtifacts(t *testing.T) {
	m, archive, row := labStageBuild(t, "arm64", labidentity.ADS)
	root := t.TempDir()
	type file struct {
		name string
		data []byte
	}
	files := []file{
		{"stage-fixture.tar.gz", archive},
		{"stage-fixture.tsv", []byte(row)},
	}
	for _, marker := range m {
		files = append(files, file{marker.name, []byte(marker.body)})
	}
	before := make(map[string][32]byte, len(files))
	for _, f := range files {
		before[f.name] = sha256.Sum256(f.data)
		if err := os.WriteFile(filepath.Join(root, f.name), f.data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	checkFiles := func() {
		t.Helper()
		entries, err := os.ReadDir(root)
		if err != nil || len(entries) != len(files) {
			t.Fatal("unexpected fixture directory entries")
		}
		for _, entry := range entries {
			digest, ok := before[entry.Name()]
			if !ok {
				t.Fatal("unexpected fixture filename")
			}
			path := filepath.Join(root, entry.Name())
			info, err := os.Lstat(path)
			if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
				t.Fatal("fixture must be a non-executable private regular file")
			}
			b, err := os.ReadFile(path)
			if err != nil || sha256.Sum256(b) != digest {
				t.Fatal("fixture file changed")
			}
		}
	}
	checkFiles()
	stagedArchive, err := os.ReadFile(filepath.Join(root, "stage-fixture.tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	stagedRow, err := os.ReadFile(filepath.Join(root, "stage-fixture.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	if !labStageMatches("arm64", labidentity.ADS, stagedArchive, string(stagedRow)) {
		t.Fatal("staged marker fixture refused")
	}
	checkFiles()
	// t.TempDir cleans up all fixture files. There is no release output,
	// installable content, extraction, artifact upload, or actual router I/O.
}
