package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestPilotApprovalBoundToProcess(t *testing.T) {
	dir := t.TempDir()
	if e := os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	actual := strings.Repeat("a", 64)
	stamp := strconv.FormatInt(time.Now().Unix(), 10)
	suffix := stamp + " " + actual
	p := filepath.Join(dir, "doh-approved")
	start, e := processIdentity(os.Getpid())
	if e != nil {
		t.Fatal(e)
	}
	for _, x := range []struct {
		body  string
		valid bool
	}{{"1 " + start + " " + suffix + "\n", false}, {"0 " + start + " " + suffix + "\n", false}, {"__PID__ " + start + " " + suffix + "\n", true}, {"__PID__ " + start + " " + suffix + "\nextra", false}, {"__PID__ 1 " + suffix + "\n", false}} {
		raw := strings.ReplaceAll(x.body, "__PID__", pidText())
		if e = os.WriteFile(p, []byte(raw), 0600); e != nil {
			t.Fatal(e)
		}
		got := pilotDoHApproval(dir)
		if (got == actual) != x.valid {
			t.Fatalf("approval %q: %q", raw, got)
		}
	}
}
