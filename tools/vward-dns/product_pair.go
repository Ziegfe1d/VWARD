package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filterpack"
	"github.com/miekg/dns"
	"io"
	"net/netip"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

// No upstream access and no mutation. In particular direct scoped evidence
// is not proof of the firmware resolving for a LAN client.
const pairZone = "scope-generation.vward-dns.invalid."

func scopeID(zones []string, probe string) string {
	zs := make([]string, len(zones))
	for i, s := range zones {
		zs[i] = strings.ToLower(dns.Fqdn(s))
	}
	sort.Strings(zs)
	return fmt.Sprintf("%x", sha256.Sum256([]byte("VWS1\x00"+strings.ToLower(dns.Fqdn(probe))+"\x00"+strings.Join(zs, "\x00"))))
}
func digestOK(s string) bool { return len(s) == 64 && strings.Trim(s, "0123456789abcdef") == "" }
func pairQuestion(key, n string) string {
	return n + "." + splitMAC(key, "pair-req:"+n) + "." + pairZone
}
func pairAnswer(q *dns.Msg, peer netip.Addr, key, state string) *dns.Msg {
	refuse := func() *dns.Msg { return new(dns.Msg).SetRcode(q, dns.RcodeRefused) }
	if peer != routerLoopback || len(key) != 32 || len(q.Question) != 1 || q.Question[0].Qtype != dns.TypeTXT || state == "" {
		return refuse()
	}
	n, _, ok := strings.Cut(q.Question[0].Name, ".")
	if !ok || len(n) != 32 || strings.Trim(n, "0123456789abcdef") != "" || !hmac.Equal([]byte(q.Question[0].Name), []byte(pairQuestion(key, n))) {
		return refuse()
	}
	ts, e := strconv.ParseUint(n[:8], 16, 32)
	now := time.Now().Unix()
	if e != nil || int64(ts) < now-12 || int64(ts) > now+2 {
		return refuse()
	}
	m := new(dns.Msg).SetReply(q)
	m.Answer = []dns.RR{&dns.TXT{Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeTXT, Class: dns.ClassINET, Ttl: 0}, Txt: []string{state, splitMAC(key, "pair-resp:"+n+":"+state)}}}
	return m
}
func pairVerify(key, n string, q, m *dns.Msg) (string, error) {
	bad := errors.New("scoped generation reply unverified")
	if m == nil || m.Id != q.Id || m.Truncated || m.Rcode != dns.RcodeSuccess || !matchesQuestion(m, q.Question[0]) || len(m.Answer) != 1 {
		return "", bad
	}
	r, ok := m.Answer[0].(*dns.TXT)
	if !ok || r.Hdr.Name != q.Question[0].Name || r.Hdr.Class != dns.ClassINET || r.Hdr.Ttl != 0 || len(r.Txt) != 2 {
		return "", bad
	}
	parts := strings.Split(r.Txt[0], " ")
	if len(parts) != 4 {
		return "", bad
	}
	g, s := parts[0], parts[1]
	if (!digestOK(g) && g != "off") || !digestOK(s) || len(parts[2]) == 0 || len(parts[3]) == 0 || len(parts[2]) > 12 || len(parts[3]) > 24 || strings.Trim(parts[2]+parts[3], "0123456789") != "" || !hmac.Equal([]byte(r.Txt[1]), []byte(splitMAC(key, "pair-resp:"+n+":"+r.Txt[0]))) {
		return "", bad
	}
	return r.Txt[0], nil
}
func getReceipt(dir string) (metricsReceipt, error) {
	var r metricsReceipt
	bad := errors.New("scoped receipt unavailable")
	f, n, e := filterpack.PrivateInput(dir, "filter-receipt", 512)
	if e != nil {
		return r, bad
	}
	defer f.Close()
	raw, e := io.ReadAll(io.LimitReader(f, 513))
	if e != nil || len(raw) != n || json.Unmarshal(raw, &r) != nil || len(r.Token) != 32 || strings.Trim(r.Token, "0123456789abcdef") != "" || !localEndpoint(r.Endpoint) {
		return r, bad
	}
	st, e := processIdentity(r.PID)
	if e != nil || r.Start != st {
		return r, bad
	}
	return r, nil
}

type pairScope struct{ Dir, Scope string }
type pairSample struct {
	State      string `json:"scope_state"`
	ScopeCount int    `json:"verified_scopes"`
	Firmware   bool   `json:"firmware_path_verified"`
	Fresh      bool   `json:"both_upstreams_verified"`
	Write      bool   `json:"write_authorized"`
}

func samplePair(store, rev, mode, g string, ss [2]pairScope, b filterpack.Budget) (pairSample, error) {
	no := pairSample{}
	bad := errors.New("two independent scoped generations not verified")
	if ss[0].Dir == ss[1].Dir || ss[0].Scope == ss[1].Scope {
		return no, bad
	}
	v, e := filterpack.ReadIntent(store)
	if e != nil || v.Revision != rev || v.Mode != mode || v.Requested != g || mode == "on" && v.Prepared != g || mode != "on" && mode != "off" {
		return no, errors.New("stale or missing scoped intent")
	}
	expected := g
	if mode == "off" {
		expected = "off"
	}
	var before [2]metricsReceipt
	for i, s := range ss {
		if !digestOK(s.Scope) {
			return no, bad
		}
		r, e := getReceipt(s.Dir)
		if e != nil {
			return no, e
		}
		before[i] = r
		n, e := splitNonce()
		if e != nil {
			return no, e
		}
		q := new(dns.Msg).SetQuestion(pairQuestion(r.Token, n), dns.TypeTXT)
		m, _, e := localControlClient(650*time.Millisecond).Exchange(q, r.Endpoint)
		if e != nil {
			return no, bad
		}
		st, e := pairVerify(r.Token, n, q, m)
		if e != nil || st != expected+" "+s.Scope+" "+strconv.Itoa(r.PID)+" "+r.Start {
			return no, bad
		}
	}
	if before[0].PID == before[1].PID || before[0].Endpoint == before[1].Endpoint || before[0].Token == before[1].Token {
		return no, bad
	}
	// Fail closed if the default proof slot is QNAME-blocked or belongs to
	// a selected DoH. Direct observation does not authorize any native client.
	for _, r := range before {
		out, e := splitReceiptProbe(r, 0)
		if e != nil || (out != "allowed;fresh_upstream=yes" && out != "policy_blocked_cname;fresh_upstream=yes") {
			return no, errors.New("one or more scoped upstreams unverified")
		}
	}
	e = filterpack.WithIntent(store, rev, mode, g, b, func() error {
		for i, s := range ss {
			r, e := getReceipt(s.Dir)
			if e != nil || r != before[i] {
				return bad
			}
		}
		return nil
	})
	if e != nil {
		return no, e
	}
	return pairSample{"local_observation_only", 2, false, true, false}, nil
}
func pairCLI(a []string) error {
	if len(a) != 8 {
		return errors.New("need store, intent revision, mode, generation, and two receipt/scope pairs")
	}
	var b filterpack.Budget
	var e error
	if a[2] == "on" {
		b, e = localFilterBudget(a[0], 0)
		if e != nil {
			return e
		}
	}
	v, e := samplePair(a[0], a[1], a[2], a[3], [2]pairScope{{a[4], a[5]}, {a[6], a[7]}}, b)
	if e != nil {
		return e
	}
	return json.NewEncoder(os.Stdout).Encode(v)
}
