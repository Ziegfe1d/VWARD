package main

import (
	"context"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Use a fresh process for each trust-store check: Go caches the system CA
// pool, and replacing SSL_CERT_FILE in a shared test process is not reliable.
func TestVPNSubscriptionLimitHelper(t *testing.T) {
	link := os.Getenv("VWARD_TEST_SUBSCRIPTION_LINK")
	if link == "" {
		t.Skip("subprocess fixture only")
	}
	nodes, err := downloadSubscription(context.Background(), link, "")
	if os.Getenv("VWARD_TEST_SUBSCRIPTION_OVER") == "1" {
		if err == nil || len(nodes) != 0 || !strings.Contains(err.Error(), "допустимый размер") {
			t.Fatalf("oversized subscription accepted: nodes=%d err=%v", len(nodes), err)
		}
	} else {
		if err != nil || len(nodes) != 1 {
			t.Fatalf("valid bounded subscription refused: nodes=%d err=%v", len(nodes), err)
		}
	}
}

func TestVPNSubscriptionLimit(t *testing.T) {
	row := "vless://11111111-1111-1111-1111-111111111111@fixture.invalid:443#FI%20One\n"
	for _, n := range []int{len(row), 2 << 20, (2 << 20) + 1, (2 << 20) + len(row)} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			payload := row + strings.Repeat("x", n-len(row))
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, payload) }))
			defer srv.Close()
			cert := filepath.Join(t.TempDir(), "cert.pem")
			if err := os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0600); err != nil {
				t.Fatal(err)
			}
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(exe, "-test.run=^TestVPNSubscriptionLimitHelper$", "-test.v")
			extra := []string{"SSL_CERT_FILE=" + cert, "VWARD_TEST_SUBSCRIPTION_LINK=" + srv.URL}
			if n > 2<<20 {
				extra = append(extra, "VWARD_TEST_SUBSCRIPTION_OVER=1")
			} else {
				extra = append(extra, "VWARD_TEST_SUBSCRIPTION_OVER=0")
			}
			cmd.Env = append(os.Environ(), extra...)
			if b, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v\n%s", err, b)
			}
		})
	}
}
