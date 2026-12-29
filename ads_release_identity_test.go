package main

import (
	"context"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"testing"

	"github.com/AdguardTeam/dnsproxy/upstream"
)

// When base and profile are unchanged, the old executable must still be
// replaced; otherwise a successful upgrade reports old DNS behavior as new.
func TestADSUpgradeRequiresCurrentBinaryIdentity(t *testing.T) {
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	p := adsProfiles[0]
	p.port = port
	c := configuration{RouterDNS: "127.0.0.1"}
	for _, tc := range []struct {
		tier string
		want bool
	}{
		{adsBase.Name + "/" + p.label + "/profile-v2", false},
		{adsHealthTier(p), true},
	} {
		srv, e := newADSProxy(netip.MustParseAddr("127.0.0.1"), port, tc.tier, nil, nil, &adsCounters{}, []upstream.Upstream{adsFakeUpstream{}})
		if e != nil {
			t.Fatal(e)
		}
		if e = srv.Start(context.Background()); e != nil {
			t.Fatal(e)
		}
		ready := adsReady(c, []adsProfile{p}, true)
		legacy := adsReady(c, []adsProfile{p}, false)
		if e = srv.Shutdown(context.Background()); e != nil {
			t.Fatal(e)
		}
		if ready != tc.want || !legacy {
			t.Fatalf("tier %s readiness current=%t legacy=%t want=%t", tc.tier, ready, legacy, tc.want)
		}
	}
}

func TestADSSameExecutableIdentity(t *testing.T) {
	if !adsSameExecutable(os.Getpid()) {
		t.Fatal("own executable not recognized")
	}
	cmd := exec.Command("/bin/sleep", "10")
	if e := cmd.Start(); e != nil {
		t.Fatal(e)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	if adsSameExecutable(cmd.Process.Pid) {
		t.Fatal("foreign executable accepted")
	}
	if adsSameExecutable(-1) {
		t.Fatal("unknown executable accepted")
	}
}
