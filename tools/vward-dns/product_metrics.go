package main

import (
	"errors"
	"flag"
	"fmt"
	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/dnsfilter"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filtermeter"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filterprofile"
	"github.com/miekg/dns"
	"io"
	"sort"
	"strings"
)

const filterStatsName = "filter-stats.vward-dns.invalid."

func filterStatsAnswer(req *dns.Msg, m *filtermeter.Meter, enabled bool) *dns.Msg {
	s := m.Snapshot()
	state := 0
	if enabled {
		state = 1
	}
	q := new(dns.Msg).SetReply(req)
	q.Answer = []dns.RR{&dns.TXT{Hdr: dns.RR_Header{Name: req.Question[0].Name, Rrtype: dns.TypeTXT, Class: dns.ClassINET}, Txt: []string{fmt.Sprintf("v1 enabled=%d total=%d blocked=%d unknown_total=%d unknown_blocked=%d client_identity=unverified", state, s.Total.Total, s.Total.Blocked, s.Unattributed.Total, s.Unattributed.Blocked)}}}
	return q
}

// This command only reads the staged snapshot from stdin, validates and reports.
// No network request, rule printout, installation or activation.
func reviewFilterProfile(args []string, r io.Reader, w io.Writer) error {
	f := flag.NewFlagSet("filter-profile-review", flag.ContinueOnError)
	id := f.String("source", "", "source identifier")
	pin := f.String("sha256", "", "expected external snapshot SHA-256")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected arguments")
	}
	var format string
	switch *id {
	case "peter-lowe":
		format = "hosts-exact"
	case "hagezi-light", "hagezi-normal", "hagezi-pro-mini", "hagezi-pro", "hagezi-pro-plusplus", "native.oppo-realme", "native.xiaomi", "native.huawei", "native.samsung", "native.apple", "native.microsoft", "native.amazon", "native.webos", "native.roku", "native.vivo":
		format = "adblock-domain-anchor"
	default:
		return errors.New("source not supported for profile review")
	}
	c, err := filterprofile.Inspect(filterprofile.Source{ID: *id, Format: format, Digest: *pin}, r, filterprofile.Limits{InputBytes: dnsfilter.MaxRuleBytes, Rules: dnsfilter.MaxRules, RuleBytes: dnsfilter.MaxRuleBytes})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "source=%s format=%s sha256=%s rules=%d policy_bytes=%d activation=none\n", *id, format, c.Source().Digest, c.Unique(), c.PolicyBytes())
	return err
}

// The device list is returned only through the private loopback receipt
// challenge; it contains opaque IDs and counters, never names, IPs or domains.
func directStatsAnswer(req *dns.Msg, m *filtermeter.Meter, enabled bool) *dns.Msg {
	s := m.Snapshot()
	state := 0
	if enabled {
		state = 1
	}
	chunks := []string{fmt.Sprintf("v2 enabled=%d total=%d blocked=%d unknown_total=%d unknown_blocked=%d", state, s.Total.Total, s.Total.Blocked, s.Unattributed.Total, s.Unattributed.Blocked)}
	ids := make([]filtermeter.ID, 0, len(s.Devices))
	for id := range s.Devices {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		c := s.Devices[id]
		chunks = append(chunks, fmt.Sprintf("%d %d %d", id, c.Total, c.Blocked))
	}
	q := new(dns.Msg).SetReply(req)
	q.Answer = []dns.RR{&dns.TXT{Hdr: dns.RR_Header{Name: req.Question[0].Name, Rrtype: dns.TypeTXT, Class: dns.ClassINET}, Txt: chunks}}
	return q
}

func globalStatsAnswer(req *dns.Msg, m *filtermeter.Meter, enabled, direct bool, generation string) *dns.Msg {
	r := directStatsAnswer(req, m, enabled)
	rr := r.Answer[0].(*dns.TXT)
	kind := 0
	if direct {
		kind = 1
	}
	rr.Txt[0] = fmt.Sprintf("v3 direct=%d generation=%s %s", kind, generation, strings.TrimPrefix(rr.Txt[0], "v2 "))
	return r
}

// The proxy's custom request handler is responsible for a valid UDP reply.
// A large device TXT answer otherwise produces an oversized datagram with
// no TC bit; the 512-byte private report reader cannot unpack it or retry.
func fitMetricsWire(r *proxy.DNSContext) {
	if r != nil && r.Proto == proxy.ProtoUDP && r.Res != nil && r.Res.Len() > 512 {
		r.Res = new(dns.Msg).SetReply(r.Req)
		r.Res.Truncated = true
	}
}
