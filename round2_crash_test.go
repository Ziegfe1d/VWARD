package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// This harness writes only a synthetic native snapshot in a temporary directory.
func TestRound2CrashHarness(t *testing.T) {
	dir := os.Getenv("ROUND2_CRASH_DIR")
	if dir == "" {
		t.Skip("subprocess only")
	}
	typ, point := os.Getenv("ROUND2_CRASH_TYPE"), os.Getenv("ROUND2_CRASH_POINT")
	c := defaults()
	c.Runtime = dir
	p := filepath.Join(dir, "native")
	raw, e := os.ReadFile(p)
	if e != nil {
		t.Fatal(e)
	}
	f := &round2Native{ipCatFixture: ipCatFixture{raw: string(raw)}}
	call := func(ctx context.Context, cmd string) (string, error) {
		out, e := f.native(ctx, cmd)
		if e != nil {
			return out, e
		}
		write := strings.HasPrefix(cmd, "ip route ") || strings.HasPrefix(cmd, "object-group fqdn Domain27 include ")
		if write {
			h, e := os.OpenFile(p, os.O_WRONLY|os.O_TRUNC, 0600)
			if e != nil {
				return "", e
			}
			if _, e = h.WriteString(f.raw); e == nil {
				e = h.Sync()
			}
			ce := h.Close()
			if e == nil {
				e = ce
			}
			if e != nil {
				return "", e
			}
		}
		if (point == "write" && write) || (point == "save" && cmd == "system configuration save") {
			fmt.Println("CRASHPOINT", typ, point)
			// Actual parent subprocess kill occurs here, not graceful shutdown.
			time.Sleep(30 * time.Second)
		}
		return out, nil
	}
	if typ == "ip" {
		feed, _ := parseIPCategoryFeed(catFeed)
		_, e = syncIPCategory(context.Background(), c, ipCatalogStatePath(dir, "telegram"), call, func(context.Context) (ipCategoryFeed, error) { return feed, nil }, func() bool { return true }, nil)
	} else {
		_, _, e = syncCatalogDomains(context.Background(), c, call, "telegram", catalogDomainCacheEntry{primary: []string{"t.me", "telegram.me", "tdesktop.com", "telegram.dog"}}, func() bool { return true })
	}
	t.Fatalf("child did not stop at crash point: %v", e)
}
func TestRound2ActualProcessCrash(t *testing.T) {
	const repeats = 5
	passed := 0
	for _, typ := range []string{"ip", "domain"} {
		for _, point := range []string{"write", "save"} {
			for n := 0; n < repeats; n++ {
				t.Run(fmt.Sprintf("%s/%s/%d", typ, point, n), func(t *testing.T) {
					dir := t.TempDir()
					t.Setenv("VWARD_CONFIG", filepath.Join(dir, "config.json"))
					c := defaults()
					c.Runtime = dir
					c.NDMC = "/no-real-ndmc"
					feed, _ := parseIPCategoryFeed(catFeed)
					manual := ipRouteLine(feed.v4[0], c.NativeTunnel)
					before := scaleRaw(1000, 150) + manual + "\n!\n"
					p := filepath.Join(dir, "native")
					if e := os.WriteFile(p, []byte(before), 0600); e != nil {
						t.Fatal(e)
					}
					ctx, stop := context.WithTimeout(context.Background(), 12*time.Second)
					defer stop()
					child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestRound2CrashHarness$", "-test.v")
					child.Env = append(os.Environ(), "ROUND2_CRASH_DIR="+dir, "ROUND2_CRASH_TYPE="+typ, "ROUND2_CRASH_POINT="+point)
					r, e := child.StdoutPipe()
					if e != nil {
						t.Fatal(e)
					}
					var stderr bytes.Buffer
					child.Stderr = &stderr
					if e = child.Start(); e != nil {
						t.Fatal(e)
					}
					defer func() { _ = child.Process.Kill(); _ = child.Wait() }()
					scan := bufio.NewScanner(r)
					found := false
					for scan.Scan() {
						if scan.Text() == "CRASHPOINT "+typ+" "+point {
							found = true
							break
						}
					}
					if !found {
						t.Fatal("child did not reach crash point", stderr.String(), scan.Err())
					}
					if e = child.Process.Kill(); e != nil {
						t.Fatal(e)
					}
					if e = child.Wait(); e == nil {
						t.Fatal("child exited without signal")
					}
					raw, e := os.ReadFile(p)
					if e != nil || string(raw) == before || !strings.Contains(string(raw), manual) {
						t.Fatal("native fixture changed incorrectly", e)
					}
					if typ == "ip" {
						state, e := readCatalogIPState(ipCatalogStatePath(dir, "telegram"), c.NativeTunnel, "telegram")
						if e != nil || !state.Pending || len(state.Owned) != 0 {
							t.Fatal("IP crash receipt", state, e)
						}
					} else if _, e := readCatalogPending(); e != nil {
						t.Fatal("domain crash receipt", e)
					}
					if e := catalogMutationGuard(c); e == nil {
						t.Fatal("guard allowed mutation after process death")
					}
					// Exercise entry-points, not just receipt reads. NDMC must never be reached.
					if e := domainsCLI(c, []string{"add", "Domain27", "another.example.net"}); e == nil || !strings.Contains(e.Error(), "незавершённое") {
						t.Fatal("CLI hold", e)
					}
					if _, e := runSelectiveCatalog(context.Background(), c, nil, &catalogCache{}, func() bool { return true }, true, true, true); e == nil || !strings.Contains(e.Error(), "незавершённое") {
						t.Fatal("worker hold", e)
					}
					unchanged, e := os.ReadFile(p)
					if e != nil || !bytes.Equal(unchanged, raw) {
						t.Fatal("post-crash native mutation", e)
					}
					passed++
				})
			}
		}
	}
	t.Logf("actual SIGKILL crash scenarios=%d", passed)
}
