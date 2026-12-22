package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/dnsfilter"
	"github.com/miekg/dns"
	"golang.org/x/sys/unix"
)

const productFilterCapability = "domain_rules_v1"

var invalidFilterInput = errors.New("filter rules require an owned 0600 regular file in an owned 0700 directory")

// Owner-only inputs use the directory and file descriptors checked here.
// There is no implicit default path, reload, or owning Keenetic configuration.
func loadProductFilter(path string) (*dnsfilter.Policy, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return nil, invalidFilterInput
	}
	dir, err := unix.Open(filepath.Dir(path), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, invalidFilterInput
	}
	defer unix.Close(dir)
	uid := uint32(os.Geteuid())
	var st unix.Stat_t
	if unix.Fstat(dir, &st) != nil || st.Uid != uid || st.Mode&07777 != 0700 {
		return nil, invalidFilterInput
	}
	fd, err := unix.Openat(dir, filepath.Base(path), unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, invalidFilterInput
	}
	f := os.NewFile(uintptr(fd), "vward-filter-rules")
	defer f.Close()
	if unix.Fstat(fd, &st) != nil || st.Uid != uid || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Mode&07777 != 0600 ||
		st.Nlink != 1 || st.Size > dnsfilter.MaxRuleBytes {
		return nil, invalidFilterInput
	}
	rules, err := dnsfilter.Parse(f)
	if err != nil {
		return nil, err
	}
	var after unix.Stat_t
	if unix.Fstat(fd, &after) != nil || st.Size != after.Size || st.Mtim != after.Mtim || st.Ctim != after.Ctim || after.Nlink != 1 {
		return nil, errors.New("filter rules changed while reading")
	}
	return rules, nil
}

func productFilterCheck(args []string) error {
	cmd := flag.NewFlagSet("filter-check", flag.ContinueOnError)
	rules := cmd.String("filter-rules", "", "explicit owned VWARD domain-rule file")
	if err := cmd.Parse(args); err != nil {
		return err
	}
	if cmd.NArg() != 0 || *rules == "" {
		return invalidFilterInput
	}
	if _, err := loadProductFilter(*rules); err != nil {
		return err
	}
	fmt.Println("filter_rules=valid; client_path=not_admitted")
	return nil
}

func filteredNameError(query *dns.Msg) *dns.Msg {
	r := new(dns.Msg).SetRcode(query, dns.RcodeNameError)
	r.RecursionAvailable = true
	return r
}
