package adaptive

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

type localProofSpy struct {
	local                                 []net.IP
	err                                   error
	localCalls, externalCalls, httpsCalls int
}

func (p *localProofSpy) LookupLocal(_ context.Context, h string) ([]net.IP, error) {
	p.localCalls++
	return p.local, p.err
}
func (p *localProofSpy) Probe(_ context.Context, h, dev string) ProbeResult {
	p.httpsCalls++
	return ProbeResult{Open, "http 200"}
}
func (p *localProofSpy) LookupVia(_ context.Context, h, dev string) []net.IP {
	p.externalCalls++
	return []net.IP{net.ParseIP("192.0.2.8")}
}
func (p *localProofSpy) ProbeAt(_ context.Context, h, dev string, ips []net.IP) ProbeResult {
	p.httpsCalls++
	return ProbeResult{Open, "http 200"}
}
func TestLocalDNSMaintenanceAcceptance(t *testing.T) {
	for _, tc := range []struct {
		name string
		ips  []net.IP
		err  error
	}{
		{"EAGAIN", nil, errors.New("resource temporarily unavailable")},
		{"timeout", nil, context.DeadlineExceeded},
		{"partial", []net.IP{net.ParseIP("192.0.2.8")}, errors.New("truncated")},
		{"empty", nil, nil},
		{"IPv6-only", []net.IP{net.ParseIP("2001:db8::8")}, nil},
		{"mixed-sinkhole", []net.IP{net.ParseIP("192.0.2.8"), net.ParseIP("::")}, nil},
		{"healthy", []net.IP{net.ParseIP("192.0.2.8")}, nil},
	} {
		for _, bound := range []bool{false, true} {
			t.Run(tc.name+map[bool]string{false: "-ordinary", true: "-dns-bound"}[bound], func(t *testing.T) {
				p := &localProofSpy{local: tc.ips, err: tc.err}
				host := "sample.example.test"
				n := &Name{Streak: 2, LastOK: time.Unix(1000, 0), VPNFail: 1, LastVPNFail: time.Unix(900, 0), Why: "previous"}
				if bound {
					n.DNSVia = "opkgtun0"
				}
				o := &Owned{Names: map[string]*Name{host: n}}
				rc := DefaultReconcile()
				rc.Every = time.Minute
				rc.TunnelDev = "opkgtun0"
				rc.DNSBlock = func() bool { return true }
				rm, ev := Reconcile(context.Background(), o, p, "eth3", rc, time.Unix(1300, 0))
				if tc.name == "healthy" {
					if len(rm) != 1 || p.localCalls != 1 || p.httpsCalls != 1 {
						t.Fatalf("healthy rm %v events %v spy %+v", rm, ev, p)
					}
					return
				}
				if len(rm) != 0 || p.localCalls != 1 || p.externalCalls != 0 || p.httpsCalls != 0 || n.Streak != 2 || n.VPNFail != 1 || n.Why != "previous" {
					t.Fatalf("local evidence invalid: rm=%v event=%v spy=%+v counters=%+v", rm, ev, p, n)
				}
			})
		}
	}
}

func TestLocalDNSHoldRequiresFreshEpoch(t *testing.T) {
	p := &localProofSpy{local: []net.IP{net.ParseIP("192.0.2.8")}}
	host := "sample.example.test"
	n := &Name{Streak: 2, LastOK: time.Unix(1000, 0), VPNFail: 1, LastVPNFail: time.Unix(900, 0), LocalProofEpoch: 17}
	o := &Owned{Names: map[string]*Name{host: n}}
	rc := DefaultReconcile()
	rc.Every = 180 * time.Second
	rc.MinGap = 240 * time.Second
	rc.LocalProofEpoch = 17
	rc.RequireLocalDNS = true
	p.err = context.DeadlineExceeded
	if rm, _ := Reconcile(context.Background(), o, p, "eth3", rc, time.Unix(1300, 0)); len(rm) != 0 || !n.LocalDNSHold || n.Streak != 2 || p.httpsCalls != 0 {
		t.Fatalf("outage did not preserve history: %+v %+v", n, p)
	}
	p.err = nil
	for _, ts := range []int64{1600, 1700, 1900, 2200} {
		rm, _ := Reconcile(context.Background(), o, p, "eth3", rc, time.Unix(ts, 0))
		if ts != 2200 && len(rm) != 0 {
			t.Fatalf("premature removal at %d", ts)
		}
		if ts == 2200 && len(rm) != 1 {
			t.Fatalf("three fresh confirmations should remove: %+v", n)
		}
	}
}

func TestLocalDNSNoNamesNoProbe(t *testing.T) {
	p := &localProofSpy{}
	rc := DefaultReconcile()
	rc.RequireLocalDNS = true
	o := &Owned{Names: map[string]*Name{}}
	rm, ev := Reconcile(context.Background(), o, p, "", rc, time.Now())
	if len(rm) != 0 || len(ev) != 0 || p.localCalls != 0 || p.externalCalls != 0 || p.httpsCalls != 0 {
		t.Fatalf("empty inventory probed: %v %v %+v", rm, ev, p)
	}
}
