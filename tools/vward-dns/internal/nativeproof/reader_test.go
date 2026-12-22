package nativeproof

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBoundedBusyBoxAcquisitionRunsOnlyNarrowReads(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ip")
	t.Setenv("UNRELATED_SENSITIVE_FD_HINT", "ignored")
	rules := filepath.Join(dir, "rules")
	routes := filepath.Join(dir, "routes")
	log := filepath.Join(dir, "log")
	if err := os.WriteFile(rules, []byte(bbRules4), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(routes, []byte(bbRoutes4), 0600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n[ -z \"$UNRELATED_SENSITIVE_FD_HINT\" ] || exit 78\nprintf '%s\\n' \"$*\" >> " + log + "\ncase \"$*\" in '-f inet -o rule list') cat " + rules + " ;; '-f inet -o route list table 135') cat " + routes + " ;; *) exit 64 ;; esac\n"
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	s := Scope{Source: addr("192.0.2.2"), Destination: addr("198.51.100.27"), Gateway: addr("198.18.1.2"), Incoming: "lan0", Egress: "tunnel0", Table: 135, Priority: 120}
	r := ReadBusyBox(context.Background(), path, s)
	if r.Reason != "table_shape_matched" || r.AttachAllowed {
		t.Fatalf("acquisition incomplete: %+v", r)
	}
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	pair := "-f inet -o rule list\n-f inet -o route list table 135\n"
	if string(b) != pair+pair {
		t.Fatalf("unexpected query argv: %q", b)
	}
	s.Table = 254
	if r = ReadBusyBox(context.Background(), path, s); r.Reason != "scope_unverified" {
		t.Fatalf("main/full table not refused: %+v", r)
	}
	b, err = os.ReadFile(log)
	if err != nil || string(b) != pair+pair {
		t.Fatal("unsafe request reached executable")
	}
}

func TestBoundedBusyBoxAcquisitionKeepsFailuresUnknown(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "ip")
	s := Scope{Source: addr("192.0.2.2"), Destination: addr("198.51.100.27"), Gateway: addr("198.18.1.2"), Incoming: "lan0", Egress: "tunnel0", Table: 135, Priority: 120}
	scripts := []string{
		"printf '%s\\n' \"unexpected snapshot\"; exit 1",
		"exec sleep 30",
		"head -c 200000 /dev/zero",
		"printf '%s' '0: from all lookup local'",
	}
	for i, script := range scripts {
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+script+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		r := ReadBusyBox(ctx, p, s)
		cancel()
		if strings.Contains(r.Reason, "matched") || r.AttachAllowed || r.ClientVerified {
			t.Fatalf("failed process %d treated as evidence: %+v", i, r)
		}
	}
}

// TestActualBusyBoxScopedLab is activated only after an isolated guest has
// created the two synthetic source/iif rule/route sets used by this test.
func TestActualBusyBoxScopedLab(t *testing.T) {
	path := os.Getenv("VWARD_SYNTHETIC_BUSYBOX_SCOPE_LAB")
	if path == "" {
		t.Skip("requires disposable guest with synthetic scoped rules")
	}
	if path != "/bin/busybox" {
		t.Fatal("wrong isolated guest applet")
	}
	scopes := []Scope{
		{Source: addr("192.0.2.2"), Destination: addr("198.51.100.27"), Gateway: addr("198.18.1.2"), Incoming: "lan0", Egress: "tunnel0", Table: 135, Priority: 120},
		{Source: addr("fd00:1::2"), Destination: addr("2001:db8:40::27"), Gateway: addr("fd00:2::2"), Incoming: "lan0", Egress: "tunnel0", Table: 135, Priority: 120},
	}
	for _, s := range scopes {
		r := ReadBusyBox(context.Background(), path, s)
		if r.Reason != "table_shape_matched" || r.AttachAllowed || r.ClientVerified || r.OwnershipVerified {
			t.Fatalf("guest shape: %+v", r)
		}
	}
}
