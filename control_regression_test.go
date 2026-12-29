package main

import (
	"bufio"
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

type auditListener struct {
	first net.Conn
	done  chan struct{}
}

func (l *auditListener) Accept() (net.Conn, error) {
	if l.first != nil {
		c := l.first
		l.first = nil
		return c, nil
	}
	<-l.done
	return nil, net.ErrClosed
}
func (l *auditListener) Close() error   { close(l.done); return nil }
func (l *auditListener) Addr() net.Addr { return nil }
func TestAuditStaleControlCommand(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b := net.Pipe()
	defer a.Close()
	l := &auditListener{b, make(chan struct{})}
	defer l.Close()
	q := make(chan req)
	go control(ctx, l, q)
	if _, e := a.Write([]byte("country DE\n")); e != nil {
		t.Fatal(e)
	}
	a.SetReadDeadline(time.Now().Add(25 * time.Millisecond))
	buf := make([]byte, 16)
	if _, e := a.Read(buf); e == nil {
		t.Fatal("wanted client timeout")
	}
	a.Close()
	time.Sleep(25 * time.Millisecond)
	select {
	case r := <-q:
		r.reply <- "done"
		t.Fatalf("request delivered after client timed out and disconnected: %q", r.command)
	case <-time.After(100 * time.Millisecond):
	}
}
func TestAuditControlNormal(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b := net.Pipe()
	defer a.Close()
	l := &auditListener{b, make(chan struct{})}
	defer l.Close()
	q := make(chan req)
	go control(ctx, l, q)
	a.SetDeadline(time.Now().Add(time.Second))
	if _, e := a.Write([]byte("status\n")); e != nil {
		t.Fatal(e)
	}
	select {
	case r := <-q:
		if r.command != "status" {
			t.Fatal(r.command)
		}
		r.reply <- "VWARD 1.0.2"
		line, e := bufio.NewReader(a).ReadString('\n')
		if e != nil || !strings.HasPrefix(line, "VWARD") {
			t.Fatal(line, e)
		}
		select {
		case <-r.ack:
		case <-time.After(time.Second):
			t.Fatal("ack not delivered")
		}
	case <-time.After(time.Second):
		t.Fatal("command not delivered")
	}
}
func TestAuditStopWait(t *testing.T) {
	c := defaults()
	c.Runtime = t.TempDir()
	f, e := os.OpenFile(filepath.Join(c.Runtime, "daemon.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	if e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		t.Fatal(e)
	}
	start := time.Now()
	unlocked := make(chan error, 1)
	go func() { time.Sleep(150 * time.Millisecond); unlocked <- syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }()
	e = waitStopped(c, time.Second)
	elapsed := time.Since(start)
	// Observing a kernel lock release does not establish a Go happens-before.
	// Join the test helper before the deferred file Close, even on a failure.
	if unlockErr := <-unlocked; unlockErr != nil {
		t.Fatal(unlockErr)
	}
	if e != nil || elapsed < 150*time.Millisecond {
		t.Fatalf("stop wait %v %v", e, elapsed)
	}
	if e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		t.Fatal(e)
	}
	if e = waitStopped(c, 50*time.Millisecond); e == nil {
		t.Fatal("active lock reported stopped")
	}
}

func TestAuditAlreadyStopped(t *testing.T) {
	c := defaults()
	c.Runtime = t.TempDir()
	if e := waitStopped(c, 0); e != nil {
		t.Fatal(e)
	}
}
