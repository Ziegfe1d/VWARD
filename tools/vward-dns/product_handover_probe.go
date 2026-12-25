package main

import (
	"errors"
	"flag"
	"io"
	"net"
	"net/netip"
	"os"
	"time"

	"github.com/miekg/dns"
	"golang.org/x/sys/unix"
)

// A deliberate local NXDOMAIN is not the same thing as timeout or a cached
// positive answer. This diagnostic can never grant forwarding readiness.
func handoverPolicyCheck(args []string) error {
	f := flag.NewFlagSet("handover-policy-check", flag.ContinueOnError)
	port := f.Int("port", 53, "local DNS port")
	scope := f.String("scope", "", "existing validated scope")
	slot := f.Int("slot", 0, "fixed scope proof slot")
	if e := f.Parse(args); e != nil || f.NArg() != 0 || !(*port == 53 || *port >= 65153 && *port <= 65158) {
		return errors.New("invalid local policy probe")
	}
	names := []string{"www.instagram.com.", "www.youtube.com.", "i.ytimg.com.", "redirector.googlevideo.com."}
	if *scope != "" {
		fd, e := unix.Open(*scope, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
		if e != nil {
			return e
		}
		file := os.NewFile(uintptr(fd), "handover-scope")
		defer file.Close()
		info, e := file.Stat()
		if e != nil || !info.Mode().IsRegular() {
			return errors.New("invalid scope file")
		}
		raw, e := io.ReadAll(io.LimitReader(file, 17000))
		if e != nil || len(raw) >= 17000 {
			return errors.New("invalid scope file")
		}
		_, name, e := parseScope(string(raw))
		if e != nil {
			return e
		}
		names = []string{name}
	}
	if *slot < 0 || *slot >= len(names) {
		return errors.New("invalid scope slot")
	}
	// Probe stock loopback only. No caller-selected external destination.
	ap := netip.AddrPortFrom(routerLoopback, uint16(*port))
	return probePolicyBlocked(ap.String(), names[*slot])
}

func probePolicyBlocked(endpoint, name string) error {
	q := new(dns.Msg).SetQuestion(name, dns.TypeA)
	cl := &dns.Client{Net: "udp", Timeout: 2 * time.Second, Dialer: &net.Dialer{LocalAddr: &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}}}
	r, _, e := cl.Exchange(q, endpoint)
	if e == nil && r != nil && r.Truncated {
		cl = &dns.Client{Net: "tcp", Timeout: 2 * time.Second, Dialer: &net.Dialer{LocalAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)}}}
		r, _, e = cl.Exchange(q, endpoint)
	}
	if e != nil || r == nil || r.Id != q.Id || !matchesQuestion(r, q.Question[0]) || r.Truncated ||
		r.Rcode != dns.RcodeNameError || len(r.Answer) != 0 {
		return errors.New("intentional policy response not observed")
	}
	return nil
}
