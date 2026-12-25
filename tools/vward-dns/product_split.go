package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/dnsfilter"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filtercmd"

	"github.com/miekg/dns"
)

const splitZone = "scope-health.vward-dns.invalid."

func splitMAC(key, s string) string {
	m := hmac.New(sha256.New, []byte(key))
	m.Write([]byte(s))
	return hex.EncodeToString(m.Sum(nil)[:16])
}
func splitQName(key, n string, slot int) string {
	s := n + "." + strconv.Itoa(slot)
	return s + "." + splitMAC(key, "req:"+s) + "." + splitZone
}
func verifySplitAnswer(key, n string, slot int, q, m *dns.Msg) (string, error) {
	bad := errors.New("unverified scoped health response")
	if q == nil || m == nil || len(q.Question) != 1 || m.Id != q.Id || q.Question[0].Name != splitQName(key, n, slot) || !matchesQuestion(m, q.Question[0]) || m.Truncated || m.Rcode != dns.RcodeSuccess || len(m.Answer) != 1 {
		return "", bad
	}
	rr, ok := m.Answer[0].(*dns.TXT)
	if !ok || rr.Hdr.Name != q.Question[0].Name || rr.Hdr.Class != dns.ClassINET || rr.Hdr.Ttl != 0 || len(rr.Txt) != 2 {
		return "", bad
	}
	s := rr.Txt[0]
	switch s {
	case "policy_blocked_qname;fresh_upstream=no", "policy_wait;fresh_upstream=no", "allowed;fresh_upstream=yes", "policy_blocked_cname;fresh_upstream=yes", "unverified;fresh_upstream=no":
	default:
		return "", bad
	}
	if !hmac.Equal([]byte(rr.Txt[1]), []byte(splitMAC(key, fmt.Sprintf("resp:%s:%d:%s", n, slot, s)))) {
		return "", bad
	}
	return s, nil
}

// A direct local observation can NEVER grant firmware-path or route-write authority.
// A token is read from the private per-process receipt; neither token nor client
// addresses are sent upstream. Only the server's own bounded proof slot is usable.
func splitNonce() (string, error) {
	n, e := newReceiptToken()
	if e != nil {
		return "", e
	}
	return fmt.Sprintf("%08x", uint32(time.Now().Unix())) + n[8:], nil
}

type splitHealthGate struct {
	mu     sync.Mutex
	busy   bool
	next   time.Time
	recent [16]string
	i      int
}

func (g *splitHealthGate) enter(n string, now time.Time) bool {
	if len(n) != 32 || strings.Trim(n, "0123456789abcdef") != "" {
		return false
	}
	u, e := strconv.ParseUint(n[:8], 16, 32)
	if e != nil || int64(u) < now.Unix()-12 || int64(u) > now.Unix()+2 {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.busy || now.Before(g.next) {
		return false
	}
	for _, x := range g.recent {
		if x == n {
			return false
		}
	}
	g.busy = true
	g.next = now.Add(2 * time.Second)
	g.recent[g.i%len(g.recent)] = n
	g.i = (g.i + 1) % len(g.recent)
	return true
}
func (g *splitHealthGate) leave() { g.mu.Lock(); g.busy = false; g.mu.Unlock() }
func scopedPositive(m *dns.Msg, q *dns.Msg) bool {
	if m == nil || m.Id != q.Id || m.Truncated || m.Rcode != dns.RcodeSuccess || !matchesQuestion(m, q.Question[0]) || len(m.Answer) > 128 {
		return false
	}
	name := strings.ToLower(q.Question[0].Name)
	seen := map[string]bool{}
	for hops := 0; hops < 12; hops++ {
		if seen[name] {
			return false
		}
		seen[name] = true
		next := ""
		pos := false
		for _, rr := range m.Answer {
			if rr.Header().Class != dns.ClassINET || !strings.EqualFold(name, rr.Header().Name) {
				continue
			}
			switch v := rr.(type) {
			case *dns.A:
				if ip := v.A.To4(); ip != nil && ip.IsGlobalUnicast() && !ip.IsPrivate() {
					pos = true
				}
			case *dns.CNAME:
				t := strings.ToLower(v.Target)
				if t == "" || next != "" && next != t {
					return false
				}
				next = t
			}
		}
		if pos {
			return next == ""
		}
		if next == "" {
			return false
		}
		name = next
	}
	return false
}
func answerSplit(question dns.Question, q *dns.Msg, peer netip.Addr, key, probe string, zones []string, rules *dnsfilter.Policy, plan *filtercmd.ServicePlan, servers []upstream.Upstream, gate *splitHealthGate) *dns.Msg {
	refuse := func() *dns.Msg { return new(dns.Msg).SetRcode(q, dns.RcodeRefused) }
	if peer != routerLoopback || len(key) != 32 || question.Qtype != dns.TypeTXT || !strings.HasSuffix(question.Name, "."+splitZone) {
		return refuse()
	}
	l := strings.Split(strings.TrimSuffix(question.Name, "."+splitZone), ".")
	if len(l) != 3 || len(l[0]) != 32 || len(l[1]) != 1 || l[1][0] < '0' || l[1][0] > '3' || !hmac.Equal([]byte(l[2]), []byte(splitMAC(key, "req:"+l[0]+"."+l[1]))) {
		return refuse()
	}
	slot := int(l[1][0] - '0')
	names := []string{"www.instagram.com.", "www.youtube.com.", "i.ytimg.com.", "redirector.googlevideo.com."}
	if probe != "" {
		names = []string{probe}
	}
	if slot >= len(names) || !inScope(names[slot], zones) || !gate.enter(l[0], time.Now()) {
		return refuse()
	}
	defer gate.leave()
	host := names[slot]
	verdict := "unverified;fresh_upstream=no"
	if rules.BlocksQuery(host) {
		verdict = "policy_blocked_qname;fresh_upstream=no"
	} else if plan.Suspended() {
		verdict = "policy_wait;fresh_upstream=no"
	} else if plan.Select(host) != nil || len(servers) > 0 {
		query := new(dns.Msg).SetQuestion(host, dns.TypeA)
		var reply *dns.Msg
		var e error
		if plan.Select(host) != nil {
			reply, e = plan.ExchangeEffective(query)
		} else {
			reply, e = servers[0].Exchange(query)
		}
		if e == nil && scopedPositive(reply, query) {
			if rules.BlocksAnswer(host, reply) {
				verdict = "policy_blocked_cname;fresh_upstream=yes"
			} else {
				verdict = "allowed;fresh_upstream=yes"
			}
		}
	}
	reply := new(dns.Msg).SetReply(q)
	reply.Answer = []dns.RR{&dns.TXT{Hdr: dns.RR_Header{Name: question.Name, Rrtype: dns.TypeTXT, Class: dns.ClassINET, Ttl: 0}, Txt: []string{verdict, splitMAC(key, fmt.Sprintf("resp:%s:%d:%s", l[0], slot, verdict))}}}
	return reply
}
func splitHealthCLI(args []string) error {
	f := flag.NewFlagSet("scope-health", flag.ContinueOnError)
	dir := f.String("stats-dir", "", "owned, private receipt directory")
	slot := f.Int("slot", -1, "one server-defined scope slot (0..3)")
	if e := f.Parse(args); e != nil {
		return e
	}
	if f.NArg() != 0 || *dir == "" || *slot < 0 || *slot > 3 {
		return errors.New("explicit stats directory and scope slot required")
	}
	s, e := readSplitReceipt(*dir, *slot)
	if e != nil {
		return e
	}
	return writeSplitObservation(os.Stdout, s)
}
func writeSplitObservation(w io.Writer, s string) error {
	obs, suffix, ok := strings.Cut(s, ";")
	if !ok {
		return errors.New("invalid observation")
	}
	fresh := suffix == "fresh_upstream=yes"
	if e := json.NewEncoder(w).Encode(struct {
		Observation string `json:"observation"`
		Fresh       bool   `json:"fresh_upstream_response"`
		Firmware    bool   `json:"firmware_path_verified"`
		Write       bool   `json:"write_authorized"`
	}{obs, fresh, false, false}); e != nil {
		return e
	}
	if !fresh {
		return errors.New("fresh upstream not verified; no routing decision")
	}
	return nil
}
func readSplitReceipt(dir string, slot int) (string, error) {
	r, e := getReceipt(dir)
	if e != nil {
		return "", e
	}
	out, e := splitReceiptProbe(r, slot)
	if e != nil {
		return "", e
	}
	after, e := getReceipt(dir)
	if e != nil || after != r {
		return "", errors.New("scoped receipt changed")
	}
	return out, nil
}
func splitReceiptProbe(r metricsReceipt, slot int) (string, error) {
	bad := errors.New("scoped health unavailable")
	nonce, e := splitNonce()
	if e != nil {
		return "", bad
	}
	q := new(dns.Msg).SetQuestion(splitQName(r.Token, nonce, slot), dns.TypeTXT)
	cl := localControlClient(8 * time.Second)
	msg, _, e := cl.Exchange(q, r.Endpoint)
	if e != nil {
		return "", bad
	}
	out, e := verifySplitAnswer(r.Token, nonce, slot, q, msg)
	if e != nil {
		return "", bad
	}
	if st, e := processIdentity(r.PID); e != nil || st != r.Start {
		return "", bad
	}
	return out, nil
}

func localControlClient(d time.Duration) *dns.Client {
	return &dns.Client{Net: "udp", Timeout: d, Dialer: &net.Dialer{LocalAddr: &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}}}
}
