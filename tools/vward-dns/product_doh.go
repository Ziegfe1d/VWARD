package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"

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
	zones := domains
	if *scope != "" {
		fd, err := unix.Open(*scope, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
		if err != nil {
			return errors.New("could not read DNS scope")
		}
		f := os.NewFile(uintptr(fd), "vward-dns-scope")
		defer f.Close()
		st, err := f.Stat()
		if err != nil || !st.Mode().IsRegular() {
			return errors.New("DNS scope is not a regular file")
		}
		data, err := io.ReadAll(io.LimitReader(f, 17000))
		if err != nil || len(data) >= 17000 {
			return errors.New("invalid DNS scope")
		}
		zones, _, err = parseScope(string(data))
		if err != nil {
			return err
		}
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
