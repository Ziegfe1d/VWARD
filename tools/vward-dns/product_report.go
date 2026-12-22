package main

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filterpack"
	"github.com/miekg/dns"
	"io"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"
)

type metricsReceipt struct {
	PID                    int
	Start, Endpoint, Token string
}
type metricsReport struct {
	Scope          string `json:"scope"`
	Enabled        bool   `json:"enabled"`
	Identity       string `json:"identity"`
	Total          uint64 `json:"total"`
	Blocked        uint64 `json:"blocked"`
	UnknownTotal   uint64 `json:"unknown_total"`
	UnknownBlocked uint64 `json:"unknown_blocked"`
}

func newReceiptToken() (string, error) {
	var b [16]byte
	_, e := rand.Read(b[:])
	return hex.EncodeToString(b[:]), e
}
func processIdentity(pid int) (string, error) {
	none := errors.New("metrics process not verified")
	if pid < 1 {
		return "", none
	}
	dir := fmt.Sprintf("/proc/%d", pid)
	a, e := os.Stat("/proc/self/exe")
	if e != nil {
		return "", none
	}
	b, e := os.Stat(dir + "/exe")
	if e != nil || !os.SameFile(a, b) {
		return "", none
	}
	s, e := os.ReadFile(dir + "/stat")
	if e != nil {
		return "", none
	}
	i := bytes.LastIndex(s, []byte(") "))
	if i < 0 {
		return "", none
	}
	fs := strings.Fields(string(s[i+2:]))
	if len(fs) < 20 {
		return "", none
	}
	if _, e = strconv.ParseUint(fs[19], 10, 64); e != nil {
		return "", none
	}
	return fs[19], nil
}
func localEndpoint(endpoint string) bool {
	ap, e := netip.ParseAddrPort(endpoint)
	if e != nil || !ap.Addr().Is4() || ap.Port() < 1024 {
		return false
	}
	if ap.Addr().IsLoopback() {
		return true
	}
	ips, e := net.InterfaceAddrs()
	if e != nil {
		return false
	}
	for _, a := range ips {
		p, e := netip.ParsePrefix(a.String())
		if e == nil && p.Addr().Unmap() == ap.Addr() {
			return true
		}
	}
	return false
}
func publishReceipt(dir, endpoint, token string) (func(), error) {
	if !localEndpoint(endpoint) || len(token) != 32 {
		return nil, errors.New("metrics scope not local")
	}
	start, e := processIdentity(os.Getpid())
	if e != nil {
		return nil, e
	}
	b, _ := json.Marshal(metricsReceipt{os.Getpid(), start, endpoint, token})
	return filterpack.HoldReceipt(dir, b)
}
func readReport(dir string) (metricsReport, error) {
	var m metricsReport
	no := errors.New("filter metrics unavailable")
	f, n, e := filterpack.PrivateInput(dir, "filter-receipt", 512)
	if e != nil {
		return m, no
	}
	b, e := io.ReadAll(io.LimitReader(f, 513))
	f.Close()
	if e != nil || len(b) != n {
		return m, no
	}
	var r metricsReceipt
	if json.Unmarshal(b, &r) != nil || !localEndpoint(r.Endpoint) || len(r.Token) != 32 {
		return m, no
	}
	if _, e = hex.DecodeString(r.Token); e != nil {
		return m, no
	}
	st, e := processIdentity(r.PID)
	if e != nil || st != r.Start {
		return m, no
	}
	q := new(dns.Msg).SetQuestion(r.Token+"."+filterStatsName, dns.TypeTXT)
	reply, _, e := (&dns.Client{Net: "udp", Timeout: 450 * time.Millisecond}).Exchange(q, r.Endpoint)
	if e != nil || reply == nil || !matchesQuestion(reply, q.Question[0]) || reply.Truncated || reply.Rcode != dns.RcodeSuccess || len(reply.Answer) != 1 {
		return m, no
	}
	rr, ok := reply.Answer[0].(*dns.TXT)
	if !ok || len(rr.Txt) != 1 || !strings.EqualFold(rr.Hdr.Name, q.Question[0].Name) {
		return m, no
	}
	var enabled int
	var total, blocked, ut, ub uint64
	if _, e = fmt.Sscanf(rr.Txt[0], "v1 enabled=%d total=%d blocked=%d unknown_total=%d unknown_blocked=%d client_identity=unverified", &enabled, &total, &blocked, &ut, &ub); e != nil {
		return m, no
	}
	want := fmt.Sprintf("v1 enabled=%d total=%d blocked=%d unknown_total=%d unknown_blocked=%d client_identity=unverified", enabled, total, blocked, ut, ub)
	if rr.Txt[0] != want || (enabled != 0 && enabled != 1) || total > 1<<53-1 || blocked > total || ut != total || ub != blocked {
		return m, no
	}
	st, e = processIdentity(r.PID)
	if e != nil || st != r.Start {
		return m, no
	}
	return metricsReport{"scoped_listener", enabled == 1, "unverified", total, blocked, ut, ub}, nil
}

func printReport(r metricsReport) error { return json.NewEncoder(os.Stdout).Encode(r) }
