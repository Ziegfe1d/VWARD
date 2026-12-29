package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestAuditChildHarness(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	dir := os.Getenv("VWARD_AUDIT_CHILD_DIR")
	if dir == "" {
		t.Skip("subprocess harness only")
	}
	c := defaults()
	c.WAN = "fixture-wan"
	c.Runtime = dir
	c.Xray = filepath.Join(dir, "fake-xray")
	p := process{}
	if e := p.launch(c, node{Name: "DE One", Country: "DE", Host: "fixture.invalid", Port: 443, ID: "11111111-1111-1111-1111-111111111111"}); e != nil {
		t.Fatal(e)
	}
	defer p.stop()
	fmt.Println("CHILD_LAUNCHED", p.cmd.Process.Pid)
	for {
		time.Sleep(time.Second)
	}
}
func TestAuditParentAbruptDeath(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "fake-xray")
	if e := os.WriteFile(f, []byte("#!/bin/sh\nprintf '%s\\n' \"$$\" > \"$VWARD_AUDIT_CHILD_DIR/pid\"\nexec sleep 3600\n"), 0700); e != nil {
		t.Fatal(e)
	}
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	cmd := exec.Command(exe, "-test.run=^TestAuditChildHarness$", "-test.v")
	cmd.Env = append(os.Environ(), "VWARD_AUDIT_CHILD_DIR="+dir)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if e = cmd.Start(); e != nil {
		t.Fatal(e)
	}
	defer cmd.Process.Kill()
	var pid int
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		b, e := os.ReadFile(filepath.Join(dir, "pid"))
		if e == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
			if pid > 1 {
				break
			}
		}
	}
	if pid < 2 {
		t.Fatal("fixture did not spawn child")
	}
	defer syscall.Kill(pid, syscall.SIGKILL)
	before, e := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if e != nil {
		t.Fatal(e)
	}
	if e = cmd.Process.Kill(); e != nil {
		t.Fatal(e)
	}
	_ = cmd.Wait()
	time.Sleep(350 * time.Millisecond)
	after, e := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	extract := func(b []byte) []string {
		var res []string
		for _, l := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(l, "State:") || strings.HasPrefix(l, "PPid:") {
				res = append(res, l)
			}
		}
		return res
	}
	fmt.Printf("PARENT_KILL before=%v after=%v err=%v\n", extract(before), extract(after), e)
	if e == nil && !strings.Contains(string(after), "State:\tZ") {
		t.Fatal("RED: exact process.launch child survives SIGKILL of supervisor")
	}
}

func TestAuditLockedProcessCycles(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	dir := t.TempDir()
	f := filepath.Join(dir, "fake-xray")
	if e := os.WriteFile(f, []byte("#!/bin/sh\nexec sleep 3600\n"), 0700); e != nil {
		t.Fatal(e)
	}
	c := defaults()
	c.WAN = "fixture-wan"
	c.Runtime = dir
	c.Xray = f
	var p process
	defer p.stop()
	pid0 := 0
	for i := 0; i < 80; i++ {
		if e := p.launch(c, node{Name: fmt.Sprintf("DE-%d", i), Country: "DE", Host: "fixture.invalid", Port: 443, ID: "11111111-1111-1111-1111-111111111111"}); e != nil {
			t.Fatal(e)
		}
		pid := p.cmd.Process.Pid
		if pid0 > 0 {
			if e := syscall.Kill(pid0, 0); e != syscall.ESRCH {
				t.Fatalf("old child remains %d: %v", pid0, e)
			}
		}
		pid0 = pid
		var wg sync.WaitGroup
		for j := 0; j < 20; j++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for k := 0; k < 10; k++ {
					runtime.Gosched()
				}
			}()
		}
		wg.Wait()
		if i%4 == 0 {
			runtime.GC()
		}
		if !p.alive() {
			t.Fatalf("false child death iter=%d", i)
		}
		if i%10 == 0 {
			time.Sleep(15 * time.Millisecond)
			if !p.alive() {
				t.Fatal("false death after scheduling")
			}
		}
	}
	p.stop()
	if e := syscall.Kill(pid0, 0); e != syscall.ESRCH {
		t.Fatalf("last child remains %d: %v", pid0, e)
	}
	if p.alive() {
		t.Fatal("stopped process alive")
	}
	fmt.Printf("LOCKED_CHILD_CYCLES=80 PASS\n")
}
