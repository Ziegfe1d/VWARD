package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/dnsfilter"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filterpack"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProductGenerationEntry(t *testing.T) {
	dir := t.TempDir()
	_ = os.Chmod(dir, 0700)
	store := filepath.Join(dir, "store")
	_ = os.Mkdir(store, 0700)
	body := "||ads.example^\n"
	_ = os.WriteFile(filepath.Join(dir, "source1"), []byte(body), 0600)
	req := map[string]any{"expected": "none", "ram_mib": 256, "sources": []map[string]any{{"id": "hagezi-light", "sha256": fmt.Sprintf("%x", sha256.Sum256([]byte(body))), "snapshot_date": "2026-12-22", "bytes": len(body), "file": "source1"}}}
	raw, _ := json.Marshal(req)
	path := filepath.Join(dir, "request")
	_ = os.WriteFile(path, raw, 0600)
	if e := run([]string{"filter-generation-prepare", "-request", path, "-store", store}); e != nil {
		t.Fatal(e)
	}
	if e := run([]string{"filter-generation-prepare", "-request", path, "-store", store}); e == nil {
		t.Fatal("lost CAS")
	}
	p, _ := dnsfilter.Parse(strings.NewReader("allow exact safe.ads.example\n"))
	live := new(filterRuntime)
	b := filterpack.Budget{RAMMiB: 256, Available: 240 << 20, FreeDisk: 100 << 20}
	if e := live.reload(store, b, p); e != nil || !live.policy().BlocksQuery("ads.example") || live.policy().BlocksQuery("safe.ads.example") {
		t.Fatal(e)
	}
	if e := live.reload(filepath.Join(dir, "absent"), b, p); e == nil || !live.policy().BlocksQuery("ads.example") {
		t.Fatal("bad reload displaced working policy")
	}
}
