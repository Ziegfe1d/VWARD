package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAuditNativeTimeoutChildPipe(t *testing.T) {
	p := filepath.Join(t.TempDir(), "ndmc")
	if e := os.WriteFile(p, []byte("#!/bin/sh\nsleep 1\n"), 0700); e != nil {
		t.Fatal(e)
	}
	c, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, e := nativeCommand(c, p, "show running-config")
	elapsed := time.Since(start)
	t.Logf("deadline=25ms elapsed=%v err=%v", elapsed, e)
	if e == nil || elapsed > 400*time.Millisecond {
		t.Fatal("native subprocess timeout held by inherited stdout pipe")
	}
}

func TestAuditNativeTimeoutNoFalseGreen(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "ndmc")
	log := filepath.Join(dir, "calls")
	body := "#!/bin/sh\nprintf '%s\\n' \"$2\" >> '" + log + "'\ncase \"$2\" in 'show running-config') printf '%s\\n' '!' 'object-group fqdn Auto_Domains' '!' 'dns-proxy' ' route object-group Auto_Domains OpkgTun0 auto' '!' ; sleep 1 & exit 0;; esac\n"
	if e := os.WriteFile(p, []byte(body), 0700); e != nil {
		t.Fatal(e)
	}
	c, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	ok, e := appendDomain(c, p, "Auto_Domains", "OpkgTun0", "fresh.example.test")
	b, be := os.ReadFile(log)
	if ok || e == nil || be != nil || string(b) != "show running-config\n" {
		t.Fatalf("unexpected success/mutation ok=%t err=%v readerr=%v calls=%q", ok, e, be, b)
	}
}
