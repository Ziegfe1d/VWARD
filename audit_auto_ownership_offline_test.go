package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestOfflineAutoManualEntryNeverPruned(t *testing.T) {
	f := autoFixture()
	g := f.groups["Auto_Domains"]
	for i := 0; i < 270; i++ {
		g.Includes = append(g.Includes, fmt.Sprintf("manual%d.example.net", i))
	}
	now := time.Now()
	old := now.AddDate(0, 0, -31)
	b := newAutoSeenBook("", old)
	b.sync(f.groups, "Auto_Domains", "OpkgTun0", old)
	b.observe("unrelated.net", now)
	out, e := applyAutoDomain(context.Background(), f.command, "Auto_Domains", "OpkgTun0", "fresh.example.com", b, now, func() bool { return true })
	if e != nil || out != "Auto_Domains_2" || len(g.Includes) != 270 {
		t.Fatalf("manual Auto entries pruned: out=%s count=%d err=%v commands=%v", out, len(g.Includes), e, f.commands)
	}
}

func TestOfflineAutoOwnershipLifecycle(t *testing.T) {
	for _, scenario := range []string{"owned", "clean-restart", "unclean-restart", "manual-edit", "manual-edit-restart", "legacy", "moved-group", "observed-active", "age-exact30", "save-lost"} {
		t.Run(scenario, func(t *testing.T) {
			f := autoFixture()
			g := f.groups["Auto_Domains"]
			for i := 0; i < 269; i++ {
				g.Includes = append(g.Includes, fmt.Sprintf("manual%d.example.net", i))
			}
			now := time.Now().Truncate(time.Second)
			old := now.AddDate(0, 0, -31)
			if scenario == "age-exact30" {
				old = now.AddDate(0, 0, -30)
			}
			path := filepath.Join(t.TempDir(), "auto.json")
			b := newAutoSeenBook(path, old)
			if scenario == "save-lost" {
				f.fail = "system configuration save"
			}
			out, e := applyAutoDomain(context.Background(), f.command, "Auto_Domains", "OpkgTun0", "own.example.net", b, old, func() bool { return true })
			if scenario == "save-lost" {
				if e == nil {
					t.Fatal("save falsely succeeded")
				}
				f.fail = ""
			} else if e != nil || out != g.ID {
				t.Fatal(out, e)
			}
			if len(g.Includes) != 270 {
				t.Fatal("expected 270")
			}
			if scenario == "legacy" {
				raw := fmt.Sprintf(`{"schema":1,"clean":true,"saved":%d,"entries":{"own.example.net":%d,"manual0.example.net":%d}}`, now.Unix(), old.Unix(), old.Unix())
				if e := os.WriteFile(path, []byte(raw), 0600); e != nil {
					t.Fatal(e)
				}
				b = newAutoSeenBook(path, now)
			}
			if scenario == "manual-edit" || scenario == "manual-edit-restart" {
				if e := rotateManualEpoch(path); e != nil {
					t.Fatal(e)
				}
			}
			if scenario == "clean-restart" || scenario == "unclean-restart" || scenario == "manual-edit-restart" {
				b.flush(now, scenario != "unclean-restart", true)
				b = newAutoSeenBook(path, now)
			}
			if scenario == "moved-group" {
				g.Includes = without(g.Includes, "own.example.net")
				g.Includes = append(g.Includes, "external.example.net")
				f.groups["Auto_Domains_2"] = &fqdnList{ID: "Auto_Domains_2", RouteArgs: "OpkgTun0 auto", Target: "OpkgTun0", Includes: []string{"own.example.net"}}
				b.sync(f.groups, "Auto_Domains", "OpkgTun0", now)
				if b.stale("own.example.net", now, "Auto_Domains_2") {
					t.Fatal("ownership inherited by new group")
				}
			}
			b.observe("unrelated.net", now)
			if scenario == "observed-active" {
				b.observe("child.own.example.net", now)
			}
			out, e = applyAutoDomain(context.Background(), f.command, "Auto_Domains", "OpkgTun0", "fresh.example.com", b, now, func() bool { return true })
			if e != nil {
				t.Fatal(e)
			}
			prune := scenario == "owned" || scenario == "clean-restart"
			if prune == hasEntry(f, g.ID, "own.example.net") && scenario != "moved-group" {
				t.Fatal("wrong owned prune state", scenario, out)
			}
			for i := 0; i < 269; i++ {
				if !hasEntry(f, g.ID, fmt.Sprintf("manual%d.example.net", i)) {
					t.Fatal("manual lost", i)
				}
			}
			if prune && out != g.ID || !prune && out != "Auto_Domains_2" {
				t.Fatal("wrong destination", scenario, out)
			}
		})
	}
}

func TestOfflineManualEpochCLI(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("VWARD_CONFIG", filepath.Join(dir, "config.json"))
	f := autoFixture()
	raw, e := json.Marshal(f.groups)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(dir, "state.json"), raw, 0600); e != nil {
		t.Fatal(e)
	}
	ndmc := filepath.Join(dir, "ndmc")
	if e = os.WriteFile(ndmc, []byte(offlineEpochCLIModel), 0700); e != nil {
		t.Fatal(e)
	}
	c := defaults()
	c.Runtime = dir
	c.NDMC = ndmc
	p := filepath.Join(dir, "auto-seen.json")
	// Listing and an unrelated service mutation must leave the epoch unchanged.
	for _, args := range [][]string{{"list"}, {"add", "domain-list7", "manual.example.com"}} {
		if e = domainsCLI(c, args); e != nil {
			t.Fatal(e)
		}
		if epoch, ok := readManualEpoch(p); !ok || epoch != "" {
			t.Fatal("unrelated command rotated epoch", args, epoch, ok)
		}
	}
	if e = domainsCLI(c, []string{"add", "Auto_Domains", "manual.example.com"}); e != nil {
		t.Fatal(e)
	}
	epoch, ok := readManualEpoch(p)
	if !ok || epoch == "" {
		t.Fatal("manual Auto add did not rotate epoch")
	}
	if e = domainsCLI(c, []string{"add", "Auto_Domains", "manual.example.com"}); e != nil {
		t.Fatal(e)
	}
	if after, ok := readManualEpoch(p); !ok || after != epoch {
		t.Fatal("idempotent add changed epoch")
	}
	if e = domainsCLI(c, []string{"remove", "Auto_Domains", "manual.example.com"}); e != nil {
		t.Fatal(e)
	}
	if after, ok := readManualEpoch(p); !ok || after == epoch {
		t.Fatal("manual remove did not rotate epoch")
	}
}

const offlineEpochCLIModel = `#!/usr/bin/env python3
import json,sys,os,time
from pathlib import Path
base=Path(__file__).parent
p=base/'state.json'
m=json.loads(p.read_text()); cmd=sys.argv[2]; f=cmd.split()
with (base/'commands.log').open('a') as log: log.write(cmd+'\n')
if cmd=='show running-config':
 for id,g in m.items():
  print('object-group fqdn '+id); print('    description '+json.dumps(g['Description'],ensure_ascii=False))
  for x in g['Includes'] or []:print('    include '+x)
  for x in g['Excludes'] or []:print('    exclude '+x)
  print('!')
 print('dns-proxy')
 for id,g in m.items():
  if g['RouteArgs']: print('    route object-group '+id+' '+g['RouteArgs'])
 print('!'); sys.exit()
if cmd=='system configuration save':sys.exit()
if f[:2]==['object-group','fqdn'] and len(f)==5:
 g=m[f[2]]; k='Includes' if f[3]=='include' else 'Excludes'; g[k]=g[k] or []
 if len(g['Includes'] or [])+len(g['Excludes'] or [])>=300: print('error: capacity');sys.exit(1)
 if f[4] not in g[k]:g[k].append(f[4])
elif f[:3]==['no','object-group','fqdn'] and len(f)==6:
 g=m[f[3]];k='Includes' if f[4]=='include' else 'Excludes';g[k]=[x for x in (g[k] or []) if x!=f[5]]
else:print('error: unsupported model command');sys.exit(1)
q=p.with_suffix('.tmp');q.write_text(json.dumps(m));q.replace(p)
`

func TestOfflineConcurrentRequests(t *testing.T) {
	f := autoFixture()
	var mu sync.Mutex
	call := func(ctx context.Context, s string) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		return f.command(ctx, s)
	}
	dir := t.TempDir()
	lock := func() (io.Closer, error) { return lockNativeLists(dir) }
	const workers = 24
	ready := make(chan struct{})
	var wg sync.WaitGroup
	b := newAutoSeenBook("", time.Now())
	d := "fresh-concurrent.example.test"
	errors := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-ready
			_, e := autoDomainStep(context.Background(), call, "Auto_Domains", "OpkgTun0", d, b, func() bool { return true }, func(context.Context, string) bool { return true }, lock)
			errors <- e
		}()
	}
	close(ready)
	wg.Wait()
	close(errors)
	for e := range errors {
		if e != nil {
			t.Fatal(e)
		}
	}
	if len(f.groups["Auto_Domains"].Includes) != 1 || f.groups["Auto_Domains"].Includes[0] != d {
		t.Fatal("duplicate/absent automatic entry", f.groups["Auto_Domains"].Includes)
	}
	if strings.Count(strings.Join(f.commands, "\n"), "system configuration save") != 1 {
		t.Fatal("multiple saves")
	}
	// Hold the same lock as explicit CLI edits, then dispatch another batch.
	hold, e := lock()
	if e != nil {
		t.Fatal(e)
	}
	f.commands = nil
	ready = make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-ready
			_, e := autoDomainStep(context.Background(), call, "Auto_Domains", "OpkgTun0", "during-manual.example.test", b, func() bool { return true }, func(context.Context, string) bool { return true }, lock)
			if e != nil {
				t.Error(e)
			}
		}()
	}
	close(ready)
	wg.Wait()
	hold.Close()
	for _, s := range f.commands {
		if s != "show running-config" {
			t.Fatal("automatic writer bypassed manual lock", s)
		}
	}
}

func TestOfflineStalePreviewCannotDropReceipt(t *testing.T) {
	f := autoFixture()
	b := newAutoSeenBook("", time.Now())
	stale, e := f.command(context.Background(), "show running-config")
	if e != nil {
		t.Fatal(e)
	}
	d := "fresh-preview.example.test"
	_, e = applyAutoDomain(context.Background(), f.command, "Auto_Domains", "OpkgTun0", d, b, time.Now(), func() bool { return true })
	if e != nil {
		t.Fatal(e)
	}
	// Preview can be cached for a minute, predating the confirmed write.
	_, e = autoDomainStep(context.Background(), f.command, "Auto_Domains", "OpkgTun0", d, b, func() bool { return true }, func(context.Context, string) bool { return true }, func() (io.Closer, error) { return testAutoLock{}, nil }, func(context.Context) (map[string]*fqdnList, error) { return parseNativeLists(stale) })
	if e != nil {
		t.Fatal(e)
	}
	b.mu.Lock()
	receipt, ok := b.entries[d]
	b.mu.Unlock()
	if !ok || receipt.Group != "Auto_Domains" {
		t.Fatal("stale preview erased confirmed ownership")
	}
}
