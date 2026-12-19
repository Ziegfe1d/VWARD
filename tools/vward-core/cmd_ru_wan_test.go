package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/adaptive"
)

func TestRUWANPreviewCLI(t *testing.T) {
	for _, tc := range []struct {
		name, input, want string
		wantError         bool
	}{
		{name: "native snapshot", input: "interface PPPoE0\n!\n", want: "candidate"},
		{name: "no established WAN", input: "interface OpkgTun0\n!\n", want: "unknown"},
		{name: "missing snapshot", input: " \n", wantError: true},
		{name: "oversize snapshot", input: strings.Repeat("x", (2<<20)+1), wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var output bytes.Buffer
			err := ruWANPreview("PPPoE0", strings.NewReader(tc.input), &output)
			if tc.wantError {
				if err == nil || output.Len() != 0 {
					t.Fatalf("want rejection with no partial output, got %v / %s", err, output.String())
				}
				return
			}
			var got adaptive.RUWANPreview
			if decErr := json.Unmarshal(output.Bytes(), &got); err != nil || decErr != nil || got.State != tc.want {
				t.Fatalf("preview = %s; err=%v decode=%v", output.String(), err, decErr)
			}
		})
	}
}

func TestRUWANCapabilityBoundToFirmware(t *testing.T) {
	file := filepath.Join(t.TempDir(), "ru-wan-accepted")
	version := []byte("synthetic firmware")
	read := func() ([]byte, error) { return version, nil }
	if _, err := ruWANCapability(file, read); err == nil {
		t.Fatal("missing proof accepted")
	}
	proof := []byte(fmt.Sprintf("ru-wan-v1 %x PPPoE0\n", sha256.Sum256(version)))
	if err := os.WriteFile(file, proof, 0600); err != nil {
		t.Fatal(err)
	}
	if wan, err := ruWANCapability(file, read); err != nil || wan != "PPPoE0" {
		t.Fatalf("exact proof: %q %v", wan, err)
	}
	version = []byte("another firmware")
	if _, err := ruWANCapability(file, read); err == nil {
		t.Fatal("stale proof accepted")
	}
	if err := os.Symlink(file, file+".link"); err != nil {
		t.Fatal(err)
	}
	if _, err := ruWANCapability(file+".link", read); err == nil {
		t.Fatal("symlink accepted")
	}
}
