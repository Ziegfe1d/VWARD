package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filterpack"
	"github.com/miekg/dns"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// Only the test binary exposes this injection point; the product CLI always
// requires a real P2P tunnel. Each child runs the same serveScoped lifecycle.
func TestCohortChild(t *testing.T) {
	if os.Getenv("VW_STAGE3_CHILD") != "yes" {
		return
	}
	z := os.Getenv("VW_STAGE3_ZONE")
	target := os.Getenv("VW_STAGE3_UP")
	ap, e := netip.ParseAddrPort(target)
	if e != nil || ap.Addr() != routerLoopback {
		t.Fatal("fixture loopback only")
	}
	u := newTunnelUpstream(target, func(c context.Context, n, a string) (net.Conn, error) {
		if n != "udp4" || a != target {
			return nil, fmt.Errorf("non-fixture target")
		}
		return (&net.Dialer{}).DialContext(c, n, a)
	})
	e = serveScoped("fixture", routerLoopback, 0, []string{z}, "canary."+z+".", nil, nil, os.Getenv("VW_STAGE3_STORE"), os.Getenv("VW_STAGE3_STATS"), os.Getenv("VW_STAGE3_PIN"), []upstream.Upstream{u})
	if e != nil {
		t.Fatal(e)
	}
}
func TestCohortActualProcesses(t *testing.T) {
	store := stageDir(t)
	udp, e := net.ListenPacket("udp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	var up atomic.Int32
	var down atomic.Bool
	srv := dns.Server{PacketConn: udp, Handler: dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		up.Add(1)
		m := new(dns.Msg).SetReply(q)
		if down.Load() {
			m.Rcode = dns.RcodeRefused
		} else {
			m.Answer = []dns.RR{ipv4Answer(q)}
		}
		_ = w.WriteMsg(m)
	})}
	ready := make(chan struct{})
	srv.NotifyStartedFunc = func() { close(ready) }
	go srv.ActivateAndServe()
	<-ready
	t.Cleanup(func() { srv.Shutdown() })
	type child struct {
		dir, zone, ep string
		pid           int
	}
	type pair [2]child
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	launch := func(z, pin string) child {
		t.Helper()
		dir := metricsTestDir(t)
		s := store
		if pin == "off" {
			s = ""
			pin = ""
		}
		cmd := exec.Command(exe, "-test.run=^TestCohortChild$")
		var logs bytes.Buffer
		cmd.Stdout = &logs
		cmd.Stderr = &logs
		cmd.Env = append(os.Environ(), "VW_STAGE3_CHILD=yes", "VW_STAGE3_ZONE="+z, "VW_STAGE3_UP="+udp.LocalAddr().String(), "VW_STAGE3_STORE="+s, "VW_STAGE3_PIN="+pin, "VW_STAGE3_STATS="+dir)
		if e := cmd.Start(); e != nil {
			t.Fatal(e)
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		t.Cleanup(func() {
			_ = cmd.Process.Signal(syscall.SIGTERM)
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				_ = cmd.Process.Kill()
			}
		})
		end := time.Now().Add(4 * time.Second)
		for time.Now().Before(end) {
			select {
			case e := <-done:
				t.Fatalf("child died: %v %s", e, logs.String())
			default:
			}
			r, e := getReceipt(dir)
			if e == nil && r.PID == cmd.Process.Pid {
				return child{dir, z, r.Endpoint, r.PID}
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("no live child receipt")
		return child{}
	}
	start := func(h string) pair { return pair{launch("alpha.test", h), launch("beta.test", h)} }
	bind := func(p pair, v filterpack.Intent) error {
		ss := [2]pairScope{}
		for j, c := range p {
			ss[j] = pairScope{c.dir, scopeID([]string{c.zone}, "canary."+c.zone+".")}
		}
		x, e := samplePair(store, v.Revision, v.Mode, v.Requested, ss, stageBudget)
		if e == nil && (x.Write || x.Firmware || !x.Fresh || x.ScopeCount != 2) {
			return fmt.Errorf("misleading scope claim: %+v", x)
		}
		return e
	}
	query := func(p pair, prefix string, rc int) {
		t.Helper()
		for _, c := range p {
			q := new(dns.Msg).SetQuestion(prefix+"."+c.zone+".", dns.TypeA)
			m, _, e := localControlClient(time.Second).Exchange(q, c.ep)
			if e != nil || m.Rcode != rc {
				t.Fatalf("%s %s expected %d: %v %v", prefix, c.zone, rc, m, e)
			}
		}
	}
	A := stageGen(t, store, "none", "old.alpha.test\nold.beta.test\n")
	v, e := filterpack.ReadIntent(store)
	if e != nil {
		t.Fatal(e)
	}
	current := start("off")
	if e = bind(current, v); e != nil {
		t.Fatal(e)
	}
	query(current, "old", dns.RcodeSuccess)
	v, e = filterpack.SetIntent(store, v.Revision, "on", A, stageBudget)
	if e != nil {
		t.Fatal(e)
	}
	pending := start(A)
	query(current, "old", dns.RcodeSuccess)
	if e = bind(pending, v); e != nil {
		t.Fatal(e)
	}
	current = pending
	before := up.Load()
	query(current, "old", dns.RcodeNameError)
	if up.Load() != before {
		t.Fatal("blocked names went upstream")
	}
	// A staged B has no effect; mixed listener generation, swapped receipt and stale owner rev must never be accepted.
	B := stageGen(t, store, A, "new.alpha.test\nnew.beta.test\n")
	query(current, "old", dns.RcodeNameError)
	query(current, "new", dns.RcodeSuccess)
	next := start(B)
	if e = bind(next, v); e == nil {
		t.Fatal("substituted unapproved B")
	}
	v, e = filterpack.SetIntent(store, v.Revision, "on", B, stageBudget)
	if e != nil {
		t.Fatal(e)
	}
	mixed := pair{next[0], current[1]}
	if e = bind(mixed, v); e == nil {
		t.Fatal("mixed generations")
	}
	swapped := pair{next[0], next[1]}
	swapped[0].dir, swapped[1].dir = swapped[1].dir, swapped[0].dir
	if e = bind(swapped, v); e == nil {
		t.Fatal("swapped roles")
	}
	// A stale PID field alone can still refer to a living copy of this executable.
	// It must match the independently reported process, not merely /proc ownership.
	shadow := next
	r, e := getReceipt(next[0].dir)
	if e != nil {
		t.Fatal(e)
	}
	r.PID = current[0].pid
	r.Start, e = processIdentity(r.PID)
	if e != nil {
		t.Fatal(e)
	}
	shadow[0].dir = metricsTestDir(t)
	raw, _ := json.Marshal(r)
	if e = os.WriteFile(filepath.Join(shadow[0].dir, "filter-receipt"), raw, 0600); e != nil {
		t.Fatal(e)
	}
	if e = bind(shadow, v); e == nil {
		t.Fatal("mismatched alive PID was accepted as the listener")
	}
	down.Store(true)
	if e = bind(next, v); e == nil {
		t.Fatal("broken upstream accepted")
	}
	query(current, "old", dns.RcodeNameError)
	down.Store(false)
	time.Sleep(2150 * time.Millisecond)
	if e = bind(next, v); e != nil {
		t.Fatal(e)
	}
	current = next
	before = up.Load()
	query(current, "new", dns.RcodeNameError)
	if up.Load() != before {
		t.Fatal("active pair did not block")
	}
	if e = os.WriteFile(filepath.Join(store, "gen-"+B), []byte("torn"), 0600); e != nil {
		t.Fatal(e)
	}
	for _, c := range current {
		p, _ := os.FindProcess(c.pid)
		_ = p.Signal(syscall.SIGHUP)
	}
	time.Sleep(100 * time.Millisecond)
	query(current, "new", dns.RcodeNameError)
	query(current, "old", dns.RcodeSuccess)
	// A failed attempt uses no signals against either current listener. After explicit
	// OFF both unfiltered replacements must prove independent forwarding and readback.
	off := start("off")
	if e = bind(off, v); e == nil {
		t.Fatal("off candidates while on")
	}
	v, e = filterpack.SetIntent(store, v.Revision, "off", "none", filterpack.Budget{})
	if e != nil {
		t.Fatal(e)
	}
	if e = bind(off, v); e != nil {
		t.Fatal(e)
	}
	current = off
	query(current, "new", dns.RcodeSuccess)
	t.Log("2 real OS listeners per pair; off -> A -> reject substituted/mixed/swapped/failed -> B -> reject corrupt reload -> off; stable previous DNS; UDP upstream calls=" + strconv.Itoa(int(up.Load())) + "; native writes=0")

}
