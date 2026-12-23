package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/miekg/dns"
	"io"
	"net"
	"net/netip"
	"os"
	"strings"

	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filtercmd"
	"golang.org/x/sys/unix"
)

func scopedDoHFlags(cmd *flag.FlagSet) (*string, *string) {
	return cmd.String("service-plan", "", "explicit prepared private scoped DoH plan"),
		cmd.String("service-catalog", "", "matching owned DoH catalog snapshot")
}

func validateScopedDoHFlags(cmd *flag.FlagSet, plan, catalog string, allowed bool) error {
	requested := false
	cmd.Visit(func(f *flag.Flag) {
		if f.Name == "service-plan" || f.Name == "service-catalog" {
			requested = true
		}
	})
	if requested && (!allowed || plan == "" || catalog == "") {
		return errors.New("need both explicit DoH plan and catalog for scoped serve or doh-plan-check")
	}
	return nil
}

func openScopedDoH(plan, catalog string, zones []string, dial filtercmd.DialContext, cfg *tls.Config) (*filtercmd.ServicePlan, int, error) {
	return filtercmd.OpenServicePlan(plan, catalog, func(domain string) bool { return inScope(domain, zones) }, cfg, dial)
}

func checkScopedDoH(args []string) error {
	cmd := flag.NewFlagSet("doh-plan-check", flag.ContinueOnError)
	scope := cmd.String("scope", "", "existing scoped listener's DNS domains")
	plan, catalog := scopedDoHFlags(cmd)
	if err := cmd.Parse(args); err != nil {
		return err
	}
	if cmd.NArg() != 0 {
		return errors.New("unexpected DoH check arguments")
	}
	if err := validateScopedDoHFlags(cmd, *plan, *catalog, true); err != nil {
		return err
	}
	zones, err := readDoHScope(*scope)
	if err != nil {
		return err
	}
	n := 0
	if *plan != "" {
		deny := func(context.Context, string, string) (net.Conn, error) {
			return nil, errors.New("DoH plan check never connects")
		}
		config, bindings, err := openScopedDoH(*plan, *catalog, zones, deny, &tls.Config{MinVersion: tls.VersionTLS12})
		if err != nil {
			return err
		}
		n = bindings
		config.Close()
	}
	fmt.Printf("doh_bindings=%d client_path=not_admitted\n", n)
	return nil
}

func readDoHScope(scope string) ([]string, error) {
	zones := domains
	if scope != "" {
		fd, err := unix.Open(scope, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
		if err != nil {
			return nil, errors.New("could not read DNS scope")
		}
		f := os.NewFile(uintptr(fd), "vward-dns-scope")
		defer f.Close()
		st, err := f.Stat()
		if err != nil || !st.Mode().IsRegular() {
			return nil, errors.New("DNS scope is not a regular file")
		}
		data, err := io.ReadAll(io.LimitReader(f, 17000))
		if err != nil || len(data) >= 17000 {
			return nil, errors.New("invalid DNS scope")
		}
		zones, _, err = parseScope(string(data))
		if err != nil {
			return nil, err
		}
	}
	return zones, nil
}

// Probe the real selected endpoint from the admitted tunnel, with the exact
// immutable plan and catalog. This produces the health input for a separate
// native transaction controller; it cannot grant route-write authority.
func scopedDoHHealth(args []string) error {
	cmd := flag.NewFlagSet("doh-scope-health", flag.ContinueOnError)
	scope := cmd.String("scope", "", "existing DNS scope")
	service := cmd.String("service", "", "exact selected service id")
	device := cmd.String("tunnel", "", "existing tunnel interface")
	plan, catalog := scopedDoHFlags(cmd)
	intent := cmd.String("service-intents", "", "current owner DoH assignments")
	inventory := cmd.String("service-inventory", "", "actual service catalog")
	if err := cmd.Parse(args); err != nil {
		return err
	}
	if cmd.NArg() != 0 || *service == "" || *device == "" || *catalog == "" || ((*plan != "") == (*intent != "")) || ((*intent != "") != (*inventory != "")) {
		return errors.New("selected service, plan, catalog and tunnel required")
	}
	zones, err := readDoHScope(*scope)
	if err != nil {
		return err
	}
	dial, err := tunnelDialer(*device)
	if err != nil {
		return err
	}
	var s *filtercmd.ServicePlan
	if *intent != "" {
		s, _, err = openScopedIntent(*intent, *catalog, *inventory, zones, dial)
	} else {
		s, _, err = openScopedDoH(*plan, *catalog, zones, filtercmd.DialContext(dial), &tls.Config{MinVersion: tls.VersionTLS12})
	}
	if err != nil {
		return err
	}
	defer s.Close()
	h, err := s.ProbeService(*service)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(h)
}

// Resolve only endpoint hostname (never client domains) using the existing
// tunnel-bound DNS upstream. Follow only the DNS answer's bounded CNAME chain.
// TLS still authenticates the selected URL hostname.
func scopedIntentBootstrap(dial dialContext) func(string) (netip.Addr, error) {
	u := newTunnelUpstream(resolvers[0], dial)
	return func(host string) (netip.Addr, error) {
		q := new(dns.Msg).SetQuestion(dns.Fqdn(host), dns.TypeA)
		r, e := u.Exchange(q)
		if e != nil || r == nil || r.Rcode != dns.RcodeSuccess {
			return netip.Addr{}, errors.New("selected DoH bootstrap unavailable")
		}
		name := q.Question[0].Name
		seen := map[string]bool{}
		for i := 0; i < 8; i++ {
			if seen[name] {
				break
			}
			seen[name] = true
			var next string
			for _, rr := range r.Answer {
				switch a := rr.(type) {
				case *dns.A:
					if strings.EqualFold(a.Hdr.Name, name) {
						ip, ok := netip.AddrFromSlice(a.A)
						if ok && ip.Unmap().IsGlobalUnicast() && !ip.Unmap().IsPrivate() && !ip.Unmap().IsLoopback() {
							return ip.Unmap(), nil
						}
					}
				case *dns.CNAME:
					if strings.EqualFold(a.Hdr.Name, name) {
						if next != "" && !strings.EqualFold(a.Target, next) {
							return netip.Addr{}, errors.New("ambiguous DoH bootstrap")
						}
						next = strings.ToLower(a.Target)
					}
				}
			}
			if next == "" {
				break
			}
			name = next
		}
		return netip.Addr{}, errors.New("no valid DoH bootstrap address")
	}
}
func openScopedIntent(intent, catalog, inventory string, zones []string, dial dialContext) (*filtercmd.ServicePlan, int, error) {
	return filtercmd.OpenIntentServicePlan(intent, catalog, inventory, func(domain string) bool { return inScope(domain, zones) }, &tls.Config{MinVersion: tls.VersionTLS12}, filtercmd.DialContext(dial), scopedIntentBootstrap(dial))
}
