package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

const running = `object-group fqdn existing
    include example.com
!
object-group fqdn Russian
    include ru
    include xn--p1ai
!
object-group fqdn AdaptiveAuto
    include old.net
!
dns-proxy
    route object-group existing OpkgTun0 auto
    route object-group Russian ISP auto
    route object-group AdaptiveAuto OpkgTun0 auto
!
`

func TestDomainDecision(t *testing.T) {
	r := parseRoutes(running)
	if r.Target["AdaptiveAuto"] != "OpkgTun0" {
		t.Fatal("autopod route not read")
	}
	for _, d := range []string{"www.example.com", "gosuslugi.ru", "xn--e1afmkfd.xn--p1ai", "old.net"} {
		if eligible(r, d, "AdaptiveAuto", "OpkgTun0") {
			t.Errorf("already assigned or RU: %s", d)
		}
	}
	if !eligible(r, "new.example.net", "AdaptiveAuto", "OpkgTun0") {
		t.Fatal("new domain not eligible")
	}
	if eligible(r, "new.example.net", "AdaptiveAuto", "OpkgTun1") {
		t.Fatal("wrong target")
	}
}
func TestProbeDecision(t *testing.T) {
	if !shouldAdd(false, true) || shouldAdd(true, true) || shouldAdd(false, false) {
		t.Fatal("bad decision")
	}
}

func TestNativeParseError(t *testing.T) {
	p := filepath.Join(t.TempDir(), "ndmc")
	if err := os.WriteFile(p, []byte("#!/bin/sh\necho 'Command::Base error[7405602]: argument parse error.'\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := nativeCommand(context.Background(), p, "test"); err == nil {
		t.Fatal("NDM error code reported as success")
	}
}
