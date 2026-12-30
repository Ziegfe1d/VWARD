package main

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestRuntimeXrayConfigSymlinkCannotClobber(t *testing.T) {
	dir := t.TempDir()
	victim := filepath.Join(dir, "sentinel")
	if e := os.WriteFile(victim, []byte("safe"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(victim, filepath.Join(dir, "xray.json")); e != nil {
		t.Fatal(e)
	}
	c := defaults()
	c.WAN = "fixture-wan"
	c.Runtime = dir
	c.Xray = filepath.Join(dir, "nonexistent")
	p := &process{}
	_ = p.launch(c, node{Name: "fixture", Host: "127.0.0.1", Port: 443, ID: "11111111-1111-1111-1111-111111111111"})
	b, e := os.ReadFile(victim)
	if e != nil || string(b) != "safe" {
		t.Fatalf("config following symlink changed harmless sentinel: bytes=%d error=%v", len(b), e)
	}
}

func TestRuntimeRejectsPublicDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "runtime")
	if e := os.Mkdir(dir, 0777); e != nil {
		t.Fatal(e)
	}
	if e := os.Chmod(dir, 0777); e != nil {
		t.Fatal(e)
	}
	if f, e := lockNativeLists(dir); e == nil {
		f.Close()
		t.Fatal("public runtime accepted")
	}
	if e := waitStopped(configuration{Runtime: dir}, time.Millisecond); e == nil {
		t.Fatal("public runtime treated as stopped")
	}
	if f, e := retirementLock(filepath.Join(dir, "lock")); e == nil {
		f.Close()
		t.Fatal("public retirement lock accepted")
	}
}

func TestRuntimeRejectsSymlinkAndKeepsPrivateFiles(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real")
	if e := os.Mkdir(real, 0700); e != nil {
		t.Fatal(e)
	}
	fake := filepath.Join(dir, "fake")
	if e := os.Symlink(real, fake); e != nil {
		t.Fatal(e)
	}
	if e := privateRuntime(fake, true); e == nil {
		t.Fatal("symlink runtime accepted")
	}
	lock := filepath.Join(real, "domains.lock")
	if e := os.Symlink(filepath.Join(real, "unknown"), lock); e != nil {
		t.Fatal(e)
	}
	if f, e := lockNativeLists(real); e == nil {
		f.Close()
		t.Fatal("symlink lock accepted")
	}
	if _, e := os.Stat(filepath.Join(real, "unknown")); !os.IsNotExist(e) {
		t.Fatalf("lock target created %v", e)
	}
	if e := os.Remove(lock); e != nil {
		t.Fatal(e)
	}
	f, e := lockNativeLists(real)
	if e != nil {
		t.Fatal(e)
	}
	f.Close()
	if e = runtimeWrite(filepath.Join(real, "pid"), []byte("123")); e != nil {
		t.Fatal(e)
	}
	if b, e := readRuntimePID(real); e != nil || string(b) != "123" {
		t.Fatalf("PID read %s %v", b, e)
	}
	if st, e := os.Stat(filepath.Join(real, "pid")); e != nil || st.Mode().Perm() != 0600 {
		t.Fatalf("PID mode %v %v", st, e)
	}
	if e = runtimeWrite(filepath.Join(real, "pid"), []byte("456")); e != nil {
		t.Fatal(e)
	}
	if b, e := readRuntimePID(real); e != nil || string(b) != "456" {
		t.Fatalf("PID replace %s %v", b, e)
	}
}

func TestRuntimeUnixControlPeerAndFilePermissions(t *testing.T) {
	dir := t.TempDir()
	c := defaults()
	c.Runtime = dir
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l, e := net.Listen("unix", socketPath(c))
	if errors.Is(e, syscall.EPERM) || errors.Is(e, syscall.EACCES) {
		t.Skipf("local IPC prohibited in sandbox: %v", e)
	}
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	if e = os.Chmod(socketPath(c), 0600); e != nil {
		t.Fatal(e)
	}
	q := make(chan req, 1)
	go control(ctx, l, q)
	done := make(chan error, 1)
	go func() {
		r, e := request(c, "status")
		if e == nil && r != "fixture" {
			e = os.ErrInvalid
		}
		done <- e
	}()
	select {
	case r := <-q:
		if r.command != "status" {
			t.Fatal(r.command)
		}
		r.reply <- "fixture"
	case <-time.After(time.Second):
		t.Fatal("valid owner socket failed")
	}
	if e = <-done; e != nil {
		t.Fatal(e)
	}
	if e = os.Chmod(socketPath(c), 0666); e != nil {
		t.Fatal(e)
	}
	if _, e = request(c, "status"); e == nil {
		t.Fatal("public control socket accepted")
	}
}

func TestRuntimeConfigSymlinkRefused(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real.json")
	if e := os.WriteFile(real, []byte(`{"components":"ads","lan":"br0","router_dns":"192.168.9.1"}`), 0600); e != nil {
		t.Fatal(e)
	}
	fake := filepath.Join(dir, "config.json")
	if e := os.Symlink(real, fake); e != nil {
		t.Fatal(e)
	}
	t.Setenv("VWARD_CONFIG", fake)
	if _, e := loadConfig(); e == nil {
		t.Fatal("symlink config accepted")
	}
}
