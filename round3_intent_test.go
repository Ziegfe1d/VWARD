package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRound3ManualIntentBlocksCrossSave(t *testing.T) {
	dir, stop := autoOptLoopFixture(t, nil)
	defer stop()
	c := defaults()
	c.NDMC = filepath.Join(dir, "ndmc")
	c.Runtime = dir
	if e := os.WriteFile(filepath.Join(dir, "fail-save-once"), nil, 0600); e != nil {
		t.Fatal(e)
	}
	e := domainsCLI(c, []string{"add", "Auto_Domains", "first.example.net"})
	if e == nil {
		t.Fatal("first save unexpectedly successful")
	}
	e = domainsCLI(c, []string{"add", "Auto_Domains", "next.example.net"})
	if e == nil || strings.Count(optRead(t, dir, "commands"), "system configuration save\n") != 1 || optRead(t, dir, "saves") != "" || optRead(t, dir, "members") != "first.example.net\n" {
		t.Fatal("unconfirmed runtime was saved by later manual command", e, optRead(t, dir, "commands"))
	}
	p, e := readCatalogPending()
	if e != nil || p.Service != "native-manual" {
		t.Fatal("durable manual receipt missing", p, e)
	}
	if e = domainsCLI(c, []string{"list"}); e != nil {
		t.Fatal("read-only blocked", e)
	}
	if e = domainsCLI(c, []string{"release"}); e != nil {
		t.Fatal("release failed", e)
	}
	if e = domainsCLI(c, []string{"add", "Auto_Domains", "next.example.net"}); e != nil {
		t.Fatal("explicit release did not resume", e)
	}
	if optRead(t, dir, "members") != "first.example.net\nnext.example.net\n" || strings.Count(optRead(t, dir, "saves"), "saved\n") != 1 || catalogPendingGuard() != nil {
		t.Fatal("wrong post-release state")
	}
}

func TestRound3IntentCrashHarness(t *testing.T) {
	dir := os.Getenv("ROUND3_CRASH_DIR")
	if dir == "" {
		t.Skip("subprocess only")
	}
	kind := os.Getenv("ROUND3_CRASH_KIND")
	c := defaults()
	c.NDMC = filepath.Join(dir, "ndmc")
	c.Runtime = dir
	c.DomainSeconds = 1
	if kind == "native-manual" {
		e := domainsCLI(c, []string{"add", "Auto_Domains", "first.example.net"})
		t.Fatalf("manual child did not reach crash point: %v", e)
	}
	q := make(chan string, 1)
	q <- "first.example.net"
	direct := &http.Client{Transport: autoOptTransport(func(r *http.Request) (*http.Response, error) { return nil, errors.New("fixture direct blocked") })}
	via := &http.Client{Transport: autoOptTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header), Request: r}, nil
	})}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	autoDomainLoop(ctx, c, newAutoSeenBook("", time.Now()), q, func() uint64 { return 1 }, direct, via, nil)
	t.Fatal("auto child did not reach crash point")
}
func TestRound3IntentActualCrash(t *testing.T) {
	const script = `#!/bin/sh
set -eu
cd "$(dirname "$0")"
printf '%s\n' "$2" >> commands
case "$2" in
 'show running-config')
   printf 'object-group fqdn Auto_Domains\n description Auto_Domains\n'
   if [ -f members ]; then while IFS= read -r d; do printf ' include %s\n' "$d"; done < members; fi
   printf '!\ndns-proxy\n route object-group Auto_Domains OpkgTun0 auto\n!\n';;
 'object-group fqdn Auto_Domains include '*)
   printf '%s\n' "${2##* }" >> members
   touch ready
   sleep 2;;
 'system configuration save')
   printf 'saved\n' >> saves;;
 *) exit 9;;
esac
`
	for _, kind := range []string{"native-auto", "native-manual"} {
		for i := 0; i < 3; i++ {
			t.Run(kind+"_"+string(rune('0'+i)), func(t *testing.T) {
				dir := t.TempDir()
				t.Setenv("VWARD_CONFIG", filepath.Join(dir, "config.json"))
				c := defaults()
				c.NDMC = filepath.Join(dir, "ndmc")
				c.Runtime = dir
				if e := os.WriteFile(c.NDMC, []byte(script), 0700); e != nil {
					t.Fatal(e)
				}
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestRound3IntentCrashHarness$", "-test.v")
				child.Env = append(os.Environ(), "ROUND3_CRASH_DIR="+dir, "ROUND3_CRASH_KIND="+kind)
				// Keep pipes out of the parent wait path if the mock shell is still asleep.
				log, e := os.Create(filepath.Join(dir, "child.log"))
				if e != nil {
					t.Fatal(e)
				}
				defer log.Close()
				child.Stdout = log
				child.Stderr = log
				if e = child.Start(); e != nil {
					t.Fatal(e)
				}
				defer func() { _ = child.Process.Kill(); _ = child.Wait() }()
				ready := filepath.Join(dir, "ready")
				at := time.Now()
				for {
					if _, e = os.Stat(ready); e == nil {
						break
					}
					if time.Since(at) > 5*time.Second {
						t.Fatal("child did not reach write", optRead(t, dir, "child.log"))
					}
					time.Sleep(10 * time.Millisecond)
				}
				if e = child.Process.Kill(); e != nil {
					t.Fatal(e)
				}
				if e = child.Wait(); e == nil {
					t.Fatal("expected SIGKILL")
				}
				p, e := readCatalogPending()
				if e != nil || p.Service != kind {
					t.Fatal("receipt lost in actual crash", p, e)
				}
				if optRead(t, dir, "members") != "first.example.net\n" || optRead(t, dir, "saves") != "" {
					t.Fatal("unexpected mock runtime")
				}
				before := optRead(t, dir, "commands")
				if e = domainsCLI(c, []string{"add", "Auto_Domains", "next.example.net"}); e == nil || !strings.Contains(e.Error(), "незавершённое") {
					t.Fatal("subsequent manual write not held", e)
				}
				if optRead(t, dir, "commands") != before {
					t.Fatal("native commands after hold")
				}
			})
		}
	}
}

func TestRound3CapacityRejectionNotPending(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("VWARD_CONFIG", filepath.Join(dir, "config.json"))
	c := defaults()
	c.Runtime = dir
	c.NDMC = filepath.Join(dir, "ndmc")
	raw := catBase + capacityPadding()
	p := filepath.Join(dir, "native")
	if e := os.WriteFile(p, []byte(raw), 0600); e != nil {
		t.Fatal(e)
	}
	log := filepath.Join(dir, "commands")
	script := "#!/bin/sh\nprintf '%s\\n' \"$2\" >> '" + log + "'\n[ \"$2\" = 'show running-config' ] || exit 9\ncat '" + p + "'\n"
	if e := os.WriteFile(c.NDMC, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	e := domainsCLI(c, []string{"add", "Domain27", "new.example.net"})
	if e == nil || !strings.Contains(e.Error(), "мягкий бюджет") || catalogPendingGuard() != nil || optRead(t, dir, "commands") != "show running-config\n" {
		t.Fatal("preflight incorrectly journaled or mutated", e)
	}
	if e = domainsCLI(c, []string{"list"}); e != nil {
		t.Fatal("read-only blocked", e)
	}
}
