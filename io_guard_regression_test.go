package main

import (
	"context"
	"fmt"
	"golang.org/x/sys/unix"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"
)

// Count actual opens of IP state receipts in a production catalog refresh
// path. Mock ndmc writes only fixture files in the isolated runtime directory.
func TestIOGuardSingleLockedDomainRead(t *testing.T) {
	c, opt := ioGuardSetup(t)
	c.NDMC = filepath.Join(c.Runtime, "ndmc")
	script := `#!/bin/sh
set -eu
cd "$(dirname "$0")"
printf '%s\n' "$2" >> commands
case "$2" in
 'show running-config') cat config.txt;;
 'object-group fqdn Domain27 include t.me') sed '/ include telegram.org/a\ include t.me' config.txt > new; mv new config.txt;;
 'system configuration save') printf saved >> saved;;
 *) exit 1;;
esac
`
	if e := os.WriteFile(c.NDMC, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(c.Runtime, "config.txt"), []byte(catBase), 0600); e != nil {
		t.Fatal(e)
	}
	fd, e := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	if e != nil {
		t.Fatal("inotify:", e)
	}
	defer unix.Close(fd)
	if _, e = unix.InotifyAddWatch(fd, opt, unix.IN_OPEN); e != nil {
		t.Fatal(e)
	}
	cache := catalogCache{domains: map[string]catalogDomainCacheEntry{"telegram": {at: time.Now(), primary: []string{"t.me"}, confirmed: []string{"t.me"}}}}
	cl := &http.Client{Transport: autoOptTransport(func(r *http.Request) (*http.Response, error) {
		return nil, fmt.Errorf("unexpected network %s", r.URL.Host)
	})}
	r, e := runSelectiveCatalog(context.Background(), c, cl, &cache, func() bool { return true }, false, true, true)
	if e != nil || !r.changed || !strings.Contains(optRead(t, c.Runtime, "config.txt"), "include t.me") || optRead(t, c.Runtime, "saved") != "saved" {
		t.Fatalf("refresh failed %+v %v commands=%s", r, e, optRead(t, c.Runtime, "commands"))
	}
	if got := optRead(t, c.Runtime, "commands"); strings.Count(got, "show running-config\n") != 5 || strings.Count(got, "system configuration save\n") != 1 {
		t.Fatalf("native calls changed: %q", got)
	}
	b := make([]byte, 8192)
	count := 0
	for {
		n, e := unix.Read(fd, b)
		if e == unix.EAGAIN {
			break
		}
		if e != nil {
			t.Fatal(e)
		}
		for i := 0; i+unix.SizeofInotifyEvent <= n; {
			ev := (*unix.InotifyEvent)(unsafe.Pointer(&b[i]))
			l := int(ev.Len)
			if i+unix.SizeofInotifyEvent+l > n {
				t.Fatal("short event")
			}
			name := strings.TrimRight(string(b[i+unix.SizeofInotifyEvent:i+unix.SizeofInotifyEvent+l]), "\x00")
			if ev.Mask&unix.IN_OPEN != 0 && strings.HasPrefix(name, "ip-owned") && strings.HasSuffix(name, ".json") {
				count++
			}
			i += unix.SizeofInotifyEvent + l
		}
	}
	if e := catalogPendingGuard(); e != nil {
		t.Fatal(e)
	}
	t.Logf("receipt opens=%d native reads=5 write=1 save=1", count)
	if count != 10 {
		t.Fatalf("want 10 receipt opens: initial guard and one authoritative guard under domains.lock; got %d", count)
	}
}

func ioGuardSetup(t *testing.T) (configuration, string) {
	t.Helper()
	d := t.TempDir()
	opt := filepath.Join(d, "opt")
	run := filepath.Join(d, "runtime")
	for _, p := range []string{opt, run} {
		if e := os.MkdirAll(p, 0700); e != nil {
			t.Fatal(e)
		}
	}
	t.Setenv("VWARD_CONFIG", filepath.Join(opt, "config.json"))
	c := defaults()
	c.Runtime = run
	for _, spec := range ipCatalogSpecs {
		if e := writeIPCategoryState(ipCatalogStatePath(opt, spec.name), ipCategoryState{Schema: 1, Tunnel: c.NativeTunnel}); e != nil {
			t.Fatal(e)
		}
	}
	return c, opt
}

// A pending file appearing after the unlocked initial read must still
// stop the write. This specifically exercises the remaining locked guard.
func TestIOGuardPendingAfterInitialRead(t *testing.T) {
	c, opt := ioGuardSetup(t)
	c.NDMC = filepath.Join(c.Runtime, "ndmc")
	path := ipCatalogStatePath(opt, "telegram")
	script := `#!/bin/sh
set -eu
cd "$(dirname "$0")"
printf '%s\n' "$2" >> commands
case "$2" in
 'show running-config') printf '%s\n' '{"Schema":1,"Tunnel":"OpkgTun0","Owned":[],"Pending":true}' > '` + path + `'; cat config.txt;;
 *) exit 1;;
esac
`
	if e := os.WriteFile(c.NDMC, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(c.Runtime, "config.txt"), []byte(catBase), 0600); e != nil {
		t.Fatal(e)
	}
	cache := catalogCache{domains: map[string]catalogDomainCacheEntry{"telegram": {at: time.Now(), primary: []string{"t.me"}, confirmed: []string{"t.me"}}}}
	cl := &http.Client{Transport: autoOptTransport(func(r *http.Request) (*http.Response, error) {
		return nil, fmt.Errorf("unexpected network %s", r.URL.Host)
	})}
	r, e := runSelectiveCatalog(context.Background(), c, cl, &cache, func() bool { return true }, false, true, true)
	if e == nil || r.changed || optRead(t, c.Runtime, "commands") != "show running-config\n" || optRead(t, c.Runtime, "config.txt") != catBase {
		t.Fatalf("locked guard lost: %+v %v %q", r, e, optRead(t, c.Runtime, "commands"))
	}
	if er := catalogPendingGuard(); er != nil {
		t.Fatal(er)
	} // no domain intent created
	s, er := readCatalogIPState(path, c.NativeTunnel, "telegram")
	if er != nil || !s.Pending {
		t.Fatal("IP receipt lost", s, er)
	}
}
