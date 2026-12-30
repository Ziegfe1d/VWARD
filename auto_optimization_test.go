package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type autoOptTransport func(*http.Request) (*http.Response, error)

func (f autoOptTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func autoOptLoopFixture(t *testing.T, input []string, pending ...bool) (string, func()) {
	return autoOptLoopFixturePrepared(t, input, nil, pending...)
}
func autoOptLoopFixturePrepared(t *testing.T, input []string, prepare func(string), pending ...bool) (string, func()) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("VWARD_CONFIG", filepath.Join(dir, "config.json"))
	script := `#!/bin/sh
set -eu
cd "$(dirname "$0")"
printf '%s\n' "$2" >> commands
case "$2" in
 'show running-config')
   printf 'object-group fqdn Auto_Domains\n    description Auto_Domains\n'
   if [ -f members ]; then while IFS= read -r d; do printf '    include %s\n' "$d"; done < members; fi
   printf '!\nobject-group fqdn Youtube\n    description YouTube\n    include youtube.com\n!\ndns-proxy\n    route object-group Auto_Domains OpkgTun0 auto\n    route object-group Youtube OpkgTun0 auto\n!\n';;
 'object-group fqdn Auto_Domains include '*)
   printf '%s\n' "${2##* }" >> members;;
 'system configuration save')
   if [ -f fail-save-once ]; then rm fail-save-once; exit 1; fi
   printf 'saved\n' >> saves;;
 *) exit 1;;
esac
`
	path := filepath.Join(dir, "ndmc")
	if e := os.WriteFile(path, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	if prepare != nil {
		prepare(dir)
	}
	c := defaults()
	c.NDMC = path
	c.Runtime = dir
	c.DomainSeconds = 1
	buf := make(chan string, 128)
	var release []func(string) time.Time
	if len(pending) > 0 && pending[0] {
		q := newAutoProbeQueue(128)
		buf = q.ch
		release = append(release, q.dequeued)
		for _, d := range input {
			q.offer(d, nil)
		}
	} else {
		for _, d := range input {
			buf <- d
		}
	}
	direct := &http.Client{Transport: autoOptTransport(func(r *http.Request) (*http.Response, error) { return nil, errors.New("fixture direct blocked") })}
	via := &http.Client{Transport: autoOptTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header), Request: r}, nil
	})}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		autoDomainLoop(ctx, c, newAutoSeenBook("", time.Now()), buf, func() uint64 { return 1 }, direct, via, nil, release...)
	}()
	stop := func() { cancel(); <-done }
	t.Cleanup(stop)
	return dir, stop
}
func optRead(t *testing.T, dir, name string) string {
	t.Helper()
	b, e := os.ReadFile(filepath.Join(dir, name))
	if errors.Is(e, os.ErrNotExist) {
		return ""
	}
	if e != nil {
		t.Fatal(e)
	}
	return string(b)
}
func optWaitSaves(t *testing.T, dir string, n int, limit time.Duration) time.Duration {
	t.Helper()
	start := time.Now()
	for time.Since(start) < limit {
		if strings.Count(optRead(t, dir, "saves"), "saved\n") >= n {
			time.Sleep(30 * time.Millisecond)
			return time.Since(start)
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("after %v saved=%d/%d commands=%s", limit, strings.Count(optRead(t, dir, "saves"), "saved\n"), n, optRead(t, dir, "commands"))
	return 0
}
func TestOptAutoQueueSkipsCheapEntriesWithoutWastingTicks(t *testing.T) {
	input := []string{"www.youtube.com"}
	for i := 0; i < 24; i++ {
		input = append(input, "www.youtube.com", "example.ru")
	}
	input = append(input, "fresh.example.net")
	dir, stop := autoOptLoopFixture(t, input)
	elapsed := optWaitSaves(t, dir, 1, 3500*time.Millisecond)
	stop()
	if optRead(t, dir, "members") != "fresh.example.net\n" {
		t.Fatal("incorrect membership")
	}
	cmds := optRead(t, dir, "commands")
	if strings.Count(cmds, "system configuration save\n") != 1 {
		t.Fatal("unexpected saves", cmds)
	}
	t.Logf("queue 50 inputs fresh saved after %v; native commands %d", elapsed, strings.Count(cmds, "\n"))
}
func TestOptAutoReusesVerifiedPreviewAfterSave(t *testing.T) {
	dir, stop := autoOptLoopFixture(t, []string{"one.example.net", "two.example.net"})
	elapsed := optWaitSaves(t, dir, 2, 5*time.Second)
	stop()
	cmds := optRead(t, dir, "commands")
	reads := strings.Count(cmds, "show running-config\n")
	saves := strings.Count(cmds, "system configuration save\n")
	t.Logf("2 saves after %v, reads=%d, saves=%d", elapsed, reads, saves)
	if reads != 5 || saves != 2 {
		t.Fatalf("expected 5 reads and 2 durable saves, got %d/%d: %s", reads, saves, cmds)
	}
	if optRead(t, dir, "members") != "one.example.net\ntwo.example.net\n" {
		t.Fatal("wrong native state")
	}
	// Each mutation still has independent fresh pre-read and post-read, then save.
	want := []string{"show running-config", "show running-config", "object-group fqdn Auto_Domains include one.example.net", "show running-config", "system configuration save", "show running-config", "object-group fqdn Auto_Domains include two.example.net", "show running-config", "system configuration save"}
	if strings.TrimSpace(cmds) != strings.Join(want, "\n") {
		t.Fatal(fmt.Sprintf("order mismatch: %s", cmds))
	}
}

func TestOptAutoCaptureDoesNotQueueIneligibleDomains(t *testing.T) {
	ch := make(chan string, 2)
	observations := 0
	publishDNSHost("example.ru", ch, func(string) { observations++ })
	publishDNSHost("local.lan", ch, func(string) { observations++ })
	publishDNSHost("fresh.example.net", ch, func(string) { observations++ })
	if observations != 3 {
		t.Fatal("lost use evidence")
	}
	if len(ch) != 1 || <-ch != "fresh.example.net" {
		t.Fatal("invalid domains filled queue")
	}
}

func TestOptNativeDomainNotParsedAsIPWithoutAllocations(t *testing.T) {
	// These names are overwhelmingly common in the auto classifier.
	a := testing.AllocsPerRun(1000, func() {
		if _, ok := nativeItemPrefix("api.example.net"); ok {
			panic("domain interpreted as IP")
		}
	})
	t.Logf("allocations per ordinary domain: %.2f", a)
	if a != 0 {
		t.Fatalf("ordinary domain should not allocate IP parse errors: %.2f", a)
	}
}
func BenchmarkOptAutoChoiceLarge(b *testing.B) {
	f := autoFixture()
	for n := 0; n < 29; n++ {
		id := fmt.Sprintf("group-%d", n)
		g := &fqdnList{ID: id, Target: "OpkgTun0", RouteArgs: "OpkgTun0 auto"}
		for i := 0; i < 270; i++ {
			g.Includes = append(g.Includes, fmt.Sprintf("d%d.g%d.example.net", i, n))
		}
		f.groups[id] = g
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if c := chooseAuto(f.groups, "Auto_Domains", "OpkgTun0", "unseen.example.org"); !c.fallback {
			b.Fatal(c)
		}
	}
}
func BenchmarkOptNativeIPDomain(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, ok := nativeItemPrefix("api.example.net"); ok {
			b.Fatal("domain as IP")
		}
	}
}

func TestOptNativePrefixEquivalence(t *testing.T) {
	ref := func(s string) (netip.Prefix, bool) {
		if p, e := netip.ParsePrefix(s); e == nil {
			return p, true
		}
		if a, e := netip.ParseAddr(s); e == nil {
			return netip.PrefixFrom(a, a.BitLen()), true
		}
		return netip.Prefix{}, false
	}
	inputs := []string{"", ".", "127.0.0.1", "192.0.2.0/24", "0.0.0.0/0", "::", "::1", "2001:db8::1/64", "fe80::1%eth0", "fe80::1%zone/odd", "::ffff:192.0.2.1", "01.0.0.1", "192.0.2.256", "1.2.3.4.example", "example.ru", "2.example.org", "1.2.3.4/33", "192.0.2.1/", "invalid/24", "[::1]", " 192.0.2.1", "192.0.2.1 ", "тест.рф", "xn--p1ai", "a/b"}
	for i := 0; i < 1024; i++ {
		inputs = append(inputs, fmt.Sprintf("%d.%d.%d.%d", i%257, (i*7)%257, (i*13)%257, (i*19)%257), fmt.Sprintf("2001:db8::%x/%d", i, i%130), fmt.Sprintf("%d.host.example.net", i))
	}
	for _, s := range inputs {
		a, ok := nativeItemPrefix(s)
		b, ok2 := ref(s)
		if a != b || ok != ok2 {
			t.Fatalf("%q got %v/%v; reference %v/%v", s, a, ok, b, ok2)
		}
	}
	t.Logf("%d parity cases", len(inputs))
}

func TestOptPendingBurstPreservesNewDomainAndUsage(t *testing.T) {
	q := newAutoProbeQueue(128)
	observed := 0
	for i := 0; i < 1000; i++ {
		q.offer("repeat.example.net", func(string) { observed++ })
	}
	q.offer("new.example.net", func(string) { observed++ })
	if observed != 1001 || len(q.ch) != 2 {
		t.Fatalf("observed=%d pending=%d, expected 1001/2", observed, len(q.ch))
	}
	d := <-q.ch
	q.dequeued(d)
	if d != "repeat.example.net" {
		t.Fatal(d)
	}
	q.offer("repeat.example.net", func(string) { observed++ })
	if len(q.ch) != 2 || <-q.ch != "new.example.net" {
		t.Fatal("new domain lost")
	}
	if d := <-q.ch; d != "repeat.example.net" {
		t.Fatal(d)
	}
}

func TestOptPendingFullDistinctCanRetry(t *testing.T) {
	q := newAutoProbeQueue(2)
	q.offer("one.example.net", nil)
	q.offer("two.example.net", nil)
	q.offer("three.example.net", nil)
	if len(q.ch) != 2 || len(q.pending) != 2 {
		t.Fatal("capacity exceeded")
	}
	q.dequeued(<-q.ch)
	q.offer("three.example.net", nil)
	q.dequeued(<-q.ch)
	if d := <-q.ch; d != "three.example.net" {
		t.Fatal("dropped domain cannot retry")
	} else {
		q.dequeued(d)
	}
	if len(q.pending) != 0 {
		t.Fatal("pending leak")
	}
}

func TestOptPendingConcurrentBounded(t *testing.T) {
	q := newAutoProbeQueue(128)
	var producers sync.WaitGroup
	done := make(chan struct{})
	go func() {
		defer close(done)
		for d := range q.ch {
			q.dequeued(d)
		}
	}()
	for w := 0; w < 4; w++ {
		producers.Add(1)
		go func() {
			defer producers.Done()
			for i := 0; i < 2000; i++ {
				q.offer(fmt.Sprintf("d%d.example.net", i%256), nil)
			}
		}()
	}
	producers.Wait()
	close(q.ch)
	<-done
	if len(q.pending) != 0 {
		t.Fatal("pending leak")
	}
}

func TestOptAutoBatch20(t *testing.T) {
	expected := os.Getenv("AUDIT_AUTO_OPT_BATCH")
	if expected == "" {
		t.Skip("explicit native call measurement")
	}
	var input []string
	for i := 0; i < 20; i++ {
		input = append(input, fmt.Sprintf("batch%d.example.net", i))
	}
	dir, stop := autoOptLoopFixture(t, input)
	elapsed := optWaitSaves(t, dir, len(input), 30*time.Second)
	stop()
	cmds := optRead(t, dir, "commands")
	reads := strings.Count(cmds, "show running-config\n")
	saves := strings.Count(cmds, "system configuration save\n")
	writes := strings.Count(cmds, "object-group fqdn Auto_Domains include ")
	t.Logf("batch20 elapsed=%v reads=%d writes=%d saves=%d total=%d", elapsed, reads, writes, saves, strings.Count(cmds, "\n"))
	if fmt.Sprint(reads) != expected || writes != 20 || saves != 20 || optRead(t, dir, "members") != strings.Join(input, "\n")+"\n" {
		t.Fatal("unexpected count/order", cmds)
	}
}

func TestOptPendingTimestampDoesNotResetOnRepeat(t *testing.T) {
	q := newAutoProbeQueue(2)
	start := time.Now()
	q.offer("repeat.example.net", nil)
	firstEnd := time.Now()
	time.Sleep(10 * time.Millisecond)
	q.offer("repeat.example.net", nil)
	stamp := q.dequeued(<-q.ch)
	if stamp.Before(start) || stamp.After(firstEnd) {
		t.Fatal("did not retain initial accepted timestamp", stamp)
	}
	if !q.dequeued("missing.example.net").IsZero() {
		t.Fatal("false timestamp")
	}
}

func TestOptAutoCaptureBurstRealWorkerTiming(t *testing.T) {
	var input []string
	for i := 0; i < 1000; i++ {
		input = append(input, "www.youtube.com", "example.ru")
	}
	input = append(input, "new.example.net")
	var buf bytes.Buffer
	old := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(old)
	dir, stop := autoOptLoopFixture(t, input, true)
	elapsed := optWaitSaves(t, dir, 1, 3500*time.Millisecond)
	stop()
	if optRead(t, dir, "members") != "new.example.net\n" {
		t.Fatal("new domain lost")
	}
	if !strings.Contains(buf.String(), "queue_ms=") || !strings.Contains(buf.String(), "processing_ms=") {
		t.Fatal("missing actual pipeline timing", buf.String())
	}
	if strings.Count(buf.String(), "Domains:") != 1 {
		t.Fatal("noisy logging", buf.String())
	}
	t.Logf("2001 observed inputs; accepted domain saved at %v; %s", elapsed, strings.TrimSpace(buf.String()))
}

// A failed native save must not be silently persisted by a later unrelated
// worker transaction. The stale preview is also invalidated, but writes
// remain held until the operator explicitly reviews/releases the receipt.
func TestOptAutoSaveErrorInvalidatesPreview(t *testing.T) {
	dir, stop := autoOptLoopFixturePrepared(t, []string{"first.example.net", "next.example.net"}, func(dir string) {
		if e := os.WriteFile(filepath.Join(dir, "fail-save-once"), nil, 0600); e != nil {
			t.Fatal(e)
		}
	})
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) && strings.Count(optRead(t, dir, "commands"), "system configuration save\n") == 0 {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(1300 * time.Millisecond)
	stop()
	cmds := optRead(t, dir, "commands")
	if strings.Count(cmds, "system configuration save\n") != 1 || optRead(t, dir, "saves") != "" || optRead(t, dir, "members") != "first.example.net\n" {
		t.Fatal("unconfirmed runtime was saved by a later candidate", cmds)
	}
	p, e := readCatalogPending()
	if e != nil || p.Service != "native-auto" {
		t.Fatal("durable auto receipt missing", p, e)
	}
}
