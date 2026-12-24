package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/miekg/dns"
)

// Native-local forwarding is deliberately restricted to the optional direct
// LAN listener. The stock front is itself a possible native upstream and must
// not use this path. This feature never changes native DNS settings.
const nativeLocalEndpoint = "127.0.0.1:53"

type nativeLocalResolver struct {
	endpoint string
	current  func() bool
}

func (n *nativeLocalResolver) resolve(q *dns.Msg, proto proxy.Proto) (*dns.Msg, error) {
	no := errors.New("native local DNS unavailable")
	if n == nil || n.current == nil || !n.current() || q == nil || len(q.Question) != 1 || q.Question[0].Qclass != dns.ClassINET || !globalLocalName(q.Question[0].Name) {
		return nil, no
	}
	// Do not convey client-chosen ECS, cookies, or extension options to the
	// native resolver. No fallback to a public/VPN/DoH resolver is permitted.
	out := new(dns.Msg).SetQuestion(q.Question[0].Name, q.Question[0].Qtype)
	out.RecursionDesired = q.RecursionDesired
	out.CheckingDisabled = q.CheckingDisabled
	send := func(network string) (*dns.Msg, error) {
		if !n.current() {
			return nil, no
		}
		d := &net.Dialer{Timeout: time.Second}
		if network == "tcp" {
			d.LocalAddr = &net.TCPAddr{IP: routerLoopback.AsSlice()}
		} else {
			d.LocalAddr = &net.UDPAddr{IP: routerLoopback.AsSlice()}
		}
		c := &dns.Client{Net: network, Dialer: d, Timeout: time.Second}
		r, _, err := c.Exchange(out, n.endpoint)
		if err != nil || r == nil || r.Id != out.Id || !matchesQuestion(r, q.Question[0]) || !n.current() {
			return nil, no
		}
		return r, nil
	}
	network := "udp"
	if proto == proxy.ProtoTCP {
		network = "tcp"
	} else if proto != proxy.ProtoUDP {
		return nil, no
	}
	r, e := send(network)
	if e != nil {
		return nil, e
	}
	if r.Truncated && network == "udp" {
		r, e = send("tcp")
		if e != nil {
			return nil, e
		}
	}
	if r.Truncated {
		return nil, no
	}
	r.Id = q.Id
	return r, nil
}

// Socket tables alone are not evidence of ownership. Match the exact DNS53
// listener inode to the firmware ndnproxy executable and reject ambiguous
// listeners (including SO_REUSEPORT). Only v4 loopback/wildcard applies to
// the fixed v4 local endpoint. Both transports must be positively observed.
func nativeLocalSocket(raw, proto string) (string, error) {
	return nativeLocalSocketFamily(raw, proto, false)
}
func nativeLocalSocketFamily(raw, proto string, v6 bool) (string, error) {
	no := errors.New("native DNS socket ownership unverified")
	if len(raw) == 0 || len(raw) > max53Table || !strings.HasSuffix(raw, "\n") {
		return "", no
	}
	rows := strings.Split(strings.TrimSuffix(raw, "\n"), "\n")
	header := strings.Fields(rows[0])
	if len(header) < 4 || header[0] != "sl" || header[1] != "local_address" || (header[2] != "rem_address" && header[2] != "remote_address") || header[3] != "st" {
		return "", no
	}
	loop := fmt.Sprintf("%08X", binary.NativeEndian.Uint32([]byte{127, 0, 0, 1}))
	zero := "00000000"
	if v6 {
		zero = strings.Repeat("0", 32)
		loop = "0000000000000000" + fmt.Sprintf("%08X", binary.NativeEndian.Uint32([]byte{0, 0, 255, 255})) + loop
	}
	found := ""
	for _, row := range rows[1:] {
		f := strings.Fields(row)
		if len(f) < 10 {
			return "", no
		}
		a, p, ok := strings.Cut(f[1], ":")
		if !ok || len(a) != len(zero) || len(p) != 4 {
			return "", no
		}
		port, e := strconv.ParseUint(p, 16, 16)
		if e != nil {
			return "", no
		}
		if port != 53 || (a != zero && a != loop) {
			continue
		}
		if proto == "tcp" && f[3] != "0A" {
			continue
		}
		if proto == "udp" && f[3] != "07" {
			return "", no
		}
		inode, e := strconv.ParseUint(f[9], 10, 64)
		if e != nil || inode == 0 || found != "" || f[7] != "0" || f[2] != zero+":0000" {
			return "", no
		}
		found = f[9]
	}
	if found == "" && !v6 {
		return "", no
	}
	return found, nil
}
func nativeRead(path string, limit int) (string, error) {
	f, e := os.Open(path)
	if e != nil {
		return "", e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, int64(limit+1)))
	if e != nil || len(b) > limit {
		return "", errors.New("native observation too large")
	}
	return string(b), nil
}
func nativeLocalSocketIDsAt(root string) ([]string, bool) {
	// IPv6 wildcard and IPv4-mapped addresses can overlap the IPv4 listener;
	// without socket v6-only evidence, require the same native owner too.
	var ids []string
	seen := map[string]bool{}
	for _, name := range []string{"udp", "tcp", "udp6", "tcp6"} {
		raw, e := nativeRead(filepath.Join(root, "net", name), max53Table)
		if e != nil {
			return nil, false
		}
		v6 := strings.HasSuffix(name, "6")
		id, e := nativeLocalSocketFamily(raw, strings.TrimSuffix(name, "6"), v6)
		if e != nil {
			return nil, false
		}
		if id != "" {
			if seen[id] {
				return nil, false
			}
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids, len(ids) >= 2
}
func firmwareNativeExecutable(exe string) bool {
	if filepath.Base(exe) != "ndnproxy" {
		return false
	}
	switch filepath.Dir(exe) {
	case "/bin", "/sbin", "/usr/bin", "/usr/sbin":
	default:
		return false
	}
	v, e := os.Stat(exe)
	if e != nil || !v.Mode().IsRegular() || v.Mode().Perm()&0022 != 0 || v.Mode().Perm()&0100 == 0 {
		return false
	}
	st, ok := v.Sys().(*syscall.Stat_t)
	return ok && st.Uid == 0
}
func nativeProcessStart(dir string) (string, bool) {
	raw, e := nativeRead(filepath.Join(dir, "stat"), 4096)
	if e != nil {
		return "", false
	}
	i := strings.LastIndex(raw, ") ")
	if i < 0 {
		return "", false
	}
	f := strings.Fields(raw[i+2:])
	if len(f) < 20 || f[0] == "Z" || f[0] == "X" {
		return "", false
	}
	_, e = strconv.ParseUint(f[19], 10, 64)
	return f[19], e == nil
}
func nativeRootProcess(dir string) bool {
	raw, e := nativeRead(filepath.Join(dir, "status"), 16384)
	if e != nil {
		return false
	}
	for _, line := range strings.Split(raw, "\n") {
		f := strings.Fields(line)
		if len(f) == 5 && f[0] == "Uid:" {
			return f[1] == "0" && f[2] == "0" && f[3] == "0" && f[4] == "0"
		}
	}
	return false
}
func observedFirmwareNativeDNS() bool {
	return observedFirmwareNativeDNSAt("/proc", firmwareNativeExecutable)
}
func observedFirmwareNativeDNSAt(root string, verify func(string) bool) bool {
	ids, ok := nativeLocalSocketIDsAt(root)
	if !ok {
		return false
	}
	entries, e := os.ReadDir(root)
	if e != nil || len(entries) > 8192 {
		return false
	}
	owners := 0
	for _, p := range entries {
		if !p.IsDir() {
			continue
		}
		name := p.Name()
		if _, e = strconv.ParseUint(name, 10, 32); e != nil {
			continue
		}
		dir := filepath.Join(root, name)
		comm, e := nativeRead(filepath.Join(dir, "comm"), 64)
		if e != nil || comm != "ndnproxy\n" {
			continue
		}
		exe, e := os.Readlink(filepath.Join(dir, "exe"))
		if e != nil || !verify(exe) || !nativeRootProcess(dir) {
			continue
		}
		before, ok := nativeProcessStart(dir)
		if !ok {
			return false
		}
		fds, e := os.ReadDir(filepath.Join(dir, "fd"))
		if e != nil || len(fds) > 2048 {
			return false
		}
		seen := map[string]bool{}
		for _, fd := range fds {
			s, e := os.Readlink(filepath.Join(dir, "fd", fd.Name()))
			if e != nil {
				continue
			}
			for _, id := range ids {
				if s == "socket:["+id+"]" {
					seen[id] = true
				}
			}
		}
		after, e := os.Readlink(filepath.Join(dir, "exe"))
		start, ok := nativeProcessStart(dir)
		if e != nil || after != exe || !ok || before != start {
			return false
		}
		if len(seen) == len(ids) {
			owners++
		} else if len(seen) != 0 {
			return false
		}
	}
	current, ok := nativeLocalSocketIDsAt(root)
	return owners == 1 && ok && strings.Join(current, ",") == strings.Join(ids, ",")
}
