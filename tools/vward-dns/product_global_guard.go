package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filterpack"
	"golang.org/x/sys/unix"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// The owner/controller must supply a complete explicit route snapshot. A
// missing protected path is never inferred to mean "ordinary only".
type globalRoutePolicy struct {
	Schema            int    `json:"schema"`
	Expires           int64  `json:"expires"`
	Ordinary          string `json:"ordinary"`
	OrdinaryInterface string `json:"ordinary_interface"`
	VPNTunnel         string `json:"vpn_tunnel"`
	VPNScopeSHA       string `json:"vpn_scope_sha256"`
	DoHPlanSHA        string `json:"service_plan_sha256"`
	DoHCatalogSHA     string `json:"service_catalog_sha256"`
	DoHEgress         string `json:"doh_egress"`
}
type globalRouteArgs struct{ ordinary, ordinaryInterface, vpnTunnel, vpnScope, plan, catalog, dohEgress string }
type globalGuard struct {
	mu      sync.Mutex
	files   map[string]globalFileStamp
	expiry  time.Time
	checked time.Time
	failed  bool
}

func readGlobalFile(path string, limit int) ([]byte, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errors.New("private global policy input required")
	}
	f, n, e := filterpack.PrivateInput(filepath.Dir(path), filepath.Base(path), limit)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	raw, e := io.ReadAll(io.LimitReader(f, int64(limit+1)))
	if e != nil || len(raw) != n {
		return nil, errors.New("global policy input changed")
	}
	return raw, nil
}

type globalFileStamp struct {
	dev, ino, parentDev, parentIno             uint64
	size, mtimeSec, mtimeNS, ctimeSec, ctimeNS int64
}

func stampGlobalFile(path string) (globalFileStamp, error) {
	no := errors.New("private topology input no longer verified")
	var st, dir unix.Stat_t
	if unix.Lstat(filepath.Dir(path), &dir) != nil || dir.Mode&unix.S_IFMT != unix.S_IFDIR || dir.Mode&07777 != 0700 || dir.Uid != uint32(os.Geteuid()) || unix.Lstat(path, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Mode&07777 != 0600 || st.Nlink != 1 || st.Uid != uint32(os.Geteuid()) || st.Size <= 0 {
		return globalFileStamp{}, no
	}
	return globalFileStamp{uint64(st.Dev), uint64(st.Ino), uint64(dir.Dev), uint64(dir.Ino), st.Size, int64(st.Mtim.Sec), int64(st.Mtim.Nsec), int64(st.Ctim.Sec), int64(st.Ctim.Nsec)}, nil
}
func globalFileSHA(path string) (string, error) {
	raw, e := readGlobalFile(path, 256<<10)
	if e != nil {
		return "", e
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw)), nil
}
func stableGlobalSHA(path string) (string, globalFileStamp, error) {
	before, e := stampGlobalFile(path)
	if e != nil {
		return "", globalFileStamp{}, e
	}
	hash, e := globalFileSHA(path)
	if e != nil {
		return "", globalFileStamp{}, e
	}
	after, e := stampGlobalFile(path)
	if e != nil || before != after {
		return "", globalFileStamp{}, errors.New("topology file changed")
	}
	return hash, before, nil
}
func noneValue(s string) string {
	if s == "" {
		return "none"
	}
	return s
}
func loadGlobalGuard(path string, a globalRouteArgs) (*globalGuard, error) {
	no := errors.New("complete private global route policy not verified")
	before, e := stampGlobalFile(path)
	if e != nil {
		return nil, no
	}
	raw, e := readGlobalFile(path, 4096)
	if e != nil {
		return nil, no
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if !uniqueTokens(d, 0) || d.Decode(new(any)) != io.EOF {
		return nil, no
	}
	var p globalRoutePolicy
	d = json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	now := time.Now()
	if d.Decode(&p) != nil || p.Schema != 1 || p.Expires <= now.Unix() || p.Expires > now.Add(24*time.Hour).Unix() || p.Ordinary != a.ordinary || p.OrdinaryInterface != a.ordinaryInterface || p.VPNTunnel != noneValue(a.vpnTunnel) || p.DoHEgress != noneValue(a.dohEgress) {
		return nil, no
	}
	after, e := stampGlobalFile(path)
	if e != nil || before != after {
		return nil, no
	}
	g := &globalGuard{files: map[string]globalFileStamp{path: before}, expiry: time.Unix(p.Expires, 0)}
	track := func(file, expected string) bool {
		if file == "" {
			return expected == "none"
		}
		if !digestOK(expected) {
			return false
		}
		if _, exists := g.files[file]; exists {
			return false
		}
		actual, stamp, e := stableGlobalSHA(file)
		if e != nil || actual != expected {
			return false
		}
		g.files[file] = stamp
		return true
	}
	for _, x := range [][2]string{{a.vpnScope, p.VPNScopeSHA}, {a.plan, p.DoHPlanSHA}, {a.catalog, p.DoHCatalogSHA}} {
		if !track(x[0], x[1]) {
			return nil, no
		}
	}
	return g, nil
}

// Changes never cause an in-memory protected name to fall back to ordinary DNS.
// A changed or expired snapshot latches refusal until controlled replacement.
// Revalidate bounded files at most once per second; expiration is checked for
// every query. The private control report uses this same admission check.
func (g *globalGuard) current() bool {
	if g == nil {
		return true
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now()
	if g.failed || !now.Before(g.expiry) {
		g.failed = true
		return false
	}
	if !g.checked.IsZero() && now.Sub(g.checked) >= 0 && now.Sub(g.checked) < time.Second {
		return true
	}
	g.checked = now
	for p, want := range g.files {
		got, e := stampGlobalFile(p)
		if e != nil || got != want {
			g.failed = true
			return false
		}
	}
	return true
}
