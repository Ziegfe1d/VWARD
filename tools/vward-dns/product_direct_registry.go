package main

// Registry mode separates durable owner-approved opaque identities from a
// short-lived address snapshot. Legacy explicit direct inventories (including
// their raw digest and dual-family contract) remain unchanged.
import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filtermeter"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filterpack"
)

type directOwnerIdentity struct {
	ID  filtermeter.ID `json:"id"`
	MAC string         `json:"mac"`
}
type directOwnerRegistry struct {
	Schema     int                   `json:"schema"`
	Segment    string                `json:"segment"`
	Interface  string                `json:"interface"`
	Address    string                `json:"address"`
	Prefix     string                `json:"prefix"`
	Identities []directOwnerIdentity `json:"identities"`
	Relays     []string              `json:"relays"`
	approved   map[filtermeter.ID]string
	byMAC      map[string]filtermeter.ID
	relaySet   map[netip.Addr]bool
}

func registryUsableAddress(a, router netip.Addr, prefix netip.Prefix) bool {
	if !a.Is4() || !a.IsPrivate() || a == router || !prefix.Contains(a) || a == prefix.Masked().Addr() {
		return false
	}
	b := a.As4()
	n := prefix.Masked().Addr().As4()
	for i := prefix.Bits(); i < 32; i++ {
		n[i/8] |= byte(1 << (7 - i%8))
	}
	return b != n
}
func parseDirectOwnerRegistry(raw []byte, prefix netip.Prefix, address netip.Addr) (*directOwnerRegistry, error) {
	no := errors.New("invalid private owner registry")
	if len(raw) == 0 || len(raw) > 32768 || !address.Is4() || !address.IsPrivate() || !prefix.IsValid() || !prefix.Addr().Is4() || !prefix.Contains(address) || prefix.Bits() < 16 || prefix.Bits() > 30 || !registryUsableAddress(address, netip.Addr{}, prefix) {
		return nil, no
	}
	if _, e := inventoryRead(bytes.NewReader(raw), 32768); e != nil {
		return nil, no
	}
	var r directOwnerRegistry
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&r) != nil || r.Schema != 2 || !frontName(r.Segment) || !frontName(r.Interface) || len(r.Interface) > 15 || r.Address != address.String() || r.Prefix != prefix.Masked().String() || len(r.Identities) < 1 || len(r.Identities) > 64 || r.Relays == nil || len(r.Relays) > 64 {
		return nil, no
	}
	r.approved = map[filtermeter.ID]string{}
	r.byMAC = map[string]filtermeter.ID{}
	r.relaySet = map[netip.Addr]bool{}
	for i, row := range r.Identities {
		mac, _ := inventoryMAC(row.MAC)
		if row.ID == 0 || mac == "" || r.approved[row.ID] != "" || r.byMAC[mac] != 0 {
			return nil, no
		}
		r.approved[row.ID] = mac
		r.byMAC[mac] = row.ID
		r.Identities[i].MAC = mac
	}
	for _, raw := range r.Relays {
		a, e := netip.ParseAddr(raw)
		if e != nil || a.String() != raw || !registryUsableAddress(a, address, prefix) || r.relaySet[a] {
			return nil, no
		}
		r.relaySet[a] = true
	}
	sort.Slice(r.Identities, func(i, j int) bool { return r.Identities[i].ID < r.Identities[j].ID })
	sort.Strings(r.Relays)
	return &r, nil
}
func registryExtends(old, next *directOwnerRegistry) bool {
	if old == nil || next == nil || old.Segment != next.Segment || old.Interface != next.Interface || old.Address != next.Address || old.Prefix != next.Prefix || strings.Join(old.Relays, "\n") != strings.Join(next.Relays, "\n") {
		return false
	}
	for id, mac := range old.approved {
		if next.approved[id] != mac {
			return false
		}
	}
	return true
}

// A native active+registered row and a current independently observed
// interface neighbor must agree. Neither a user hostname/OUI nor an ARP row
// alone is enrollment. Ambiguous MACs or active duplicate addresses receive
// no identity. Relays are never attributed as endpoint clients.
func registryClients(r *directOwnerRegistry, prefix netip.Prefix, address netip.Addr, rows []inventoryHost, peers map[netip.Addr]string) map[netip.Addr]directClient {
	out := map[netip.Addr]directClient{}
	if r == nil {
		return out
	}
	macCounts := map[string]int{}
	ipCounts := map[netip.Addr]int{}
	for _, h := range rows {
		mac, _ := inventoryMAC(h.MAC)
		if mac != "" {
			macCounts[mac]++
		}
		if a, e := netip.ParseAddr(h.IP); e == nil && h.Active {
			ipCounts[a.Unmap()]++
		}
	}
	for _, h := range rows {
		mac, _ := inventoryMAC(h.MAC)
		id := r.byMAC[mac]
		a, e := netip.ParseAddr(h.IP)
		if id == 0 || !h.Active || !h.Registered || macCounts[mac] != 1 || e != nil || !registryUsableAddress(a, address, prefix) || ipCounts[a] != 1 || r.relaySet[a] || peers[a] != mac {
			continue
		}
		out[a] = directClient{id, mac}
	}
	return out
}

type directRegistryObserver func(context.Context, *directOwnerRegistry, netip.Prefix, netip.Addr) (map[netip.Addr]directClient, error)
type directRegistrySnapshot struct {
	clients            map[netip.Addr]directClient
	expires, refreshAt time.Time
}
type directRegistryLive struct {
	registry   *directOwnerRegistry
	prefix     netip.Prefix
	address    netip.Addr
	observe    directRegistryObserver
	state      atomic.Pointer[directRegistrySnapshot]
	refreshing atomic.Bool
}

const directRegistryLease = 60 * time.Second
const directRegistryRenew = 45 * time.Second
const directRegistryRetry = 10 * time.Second

func (l *directRegistryLive) refresh(ctx context.Context, now time.Time) error {
	no := errors.New("registered address observation unavailable")
	if l == nil || l.registry == nil || l.observe == nil {
		return no
	}
	c, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	rows, e := l.observe(c, l.registry, l.prefix, l.address)
	if e == nil && c.Err() != nil {
		e = c.Err()
	}
	clients := map[netip.Addr]directClient{}
	seen := map[filtermeter.ID]bool{}
	if e == nil {
		for a, row := range rows {
			if !registryUsableAddress(a, l.address, l.prefix) || l.registry.relaySet[a] || row.id == 0 || l.registry.approved[row.id] != row.mac || seen[row.id] {
				e = no
				break
			}
			seen[row.id] = true
			clients[a] = row
		}
	}
	if e != nil {
		// Registration/neighbor read failure immediately clears attributed
		// addresses. The unchanged LAN gate may still provide base filtering.
		l.state.Store(&directRegistrySnapshot{clients: map[netip.Addr]directClient{}, expires: now, refreshAt: now.Add(directRegistryRetry)})
		return e
	}
	l.state.Store(&directRegistrySnapshot{clients: clients, expires: now.Add(directRegistryLease), refreshAt: now.Add(directRegistryRenew)})
	return nil
}
func (l *directRegistryLive) current(now time.Time) *directRegistrySnapshot {
	return l.currentWithRefresh(now, true)
}
func (l *directRegistryLive) currentWithRefresh(now time.Time, permit bool) *directRegistrySnapshot {
	s := l.state.Load()
	if permit && (s == nil || !now.Before(s.refreshAt)) && l.refreshing.CompareAndSwap(false, true) {
		go func() { defer l.refreshing.Store(false); _ = l.refresh(context.Background(), time.Now()) }()
	}
	if s == nil || !now.Before(s.expires) {
		return nil
	}
	return s
}

// Fixed local native RCI path, bounded response, no proxy, caller headers,
// redirect, credentials or external destination. Existing panel consumes the
// same native show/ip/hotspot registered/active/IP/MAC fields.
func directRegistryRCI(ctx context.Context, endpoint, segment string, limit int) ([]byte, error) {
	no := errors.New("native registration read unavailable")
	switch endpoint {
	case "show/interface", "show/interface/system-name":
		if !frontName(segment) || limit != 65536 {
			return nil, no
		}
	case "show/ip/hotspot":
		if segment != "" || limit != inventoryLimit {
			return nil, no
		}
	default:
		return nil, no
	}
	target := "http://127.0.0.1:79/rci/" + endpoint
	if segment != "" {
		target += "?name=" + url.QueryEscape(segment)
	}
	transport := &http.Transport{DisableKeepAlives: true, DisableCompression: true,
		DialContext: func(c context.Context, network, address string) (net.Conn, error) {
			if network != "tcp" || address != "127.0.0.1:79" {
				return nil, no
			}
			return (&net.Dialer{Timeout: time.Second}).DialContext(c, "tcp4", address)
		}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 1500 * time.Millisecond, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if e != nil {
		return nil, no
	}
	resp, e := client.Do(req)
	if e != nil {
		return nil, no
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ContentLength > int64(limit) {
		return nil, no
	}
	return inventoryRead(resp.Body, limit)
}

// A diagnostic/error envelope can include a partial host list with HTTP
// status 200. It is not a trusted registration observation. Leave unknown
// non-diagnostic metadata to the existing strict duplicate/shape parser.
func parseRegistryNativeHosts(raw []byte) ([]inventoryHost, error) {
	var envelope map[string]json.RawMessage
	if json.Unmarshal(raw, &envelope) != nil || envelope == nil {
		return nil, errors.New("native hotspot envelope unavailable")
	}
	hostKeys := 0
	for k := range envelope {
		switch strings.ToLower(k) {
		case "status", "error", "errors", "warning", "warnings", "diagnostic", "diagnostics":
			return nil, errors.New("native hotspot diagnostic envelope")
		case "host", "hosts":
			if k != strings.ToLower(k) {
				return nil, errors.New("native hotspot ambiguous key")
			}
			hostKeys++
		}
	}
	if hostKeys != 1 {
		return nil, errors.New("native hotspot ambiguous rows")
	}
	return inventoryHosts(bytes.NewReader(raw))
}
func observeDirectRegistry(ctx context.Context, r *directOwnerRegistry, prefix netip.Prefix, address netip.Addr) (map[netip.Addr]directClient, error) {
	no := errors.New("native registration or LAN neighbor observation unavailable")
	if r == nil {
		return nil, no
	}
	raw, e := directRegistryRCI(ctx, "show/interface/system-name", r.Segment, 65536)
	if e != nil {
		return nil, no
	}
	var dev string
	if json.Unmarshal(raw, &dev) != nil {
		var obj map[string]any
		if json.Unmarshal(raw, &obj) != nil {
			return nil, no
		}
		a, _ := obj["system-name"].(string)
		b, _ := obj["name"].(string)
		if a != "" && b != "" && a != b {
			return nil, no
		}
		dev = a
		if dev == "" {
			dev = b
		}
	}
	if dev != r.Interface {
		return nil, no
	}
	raw, e = directRegistryRCI(ctx, "show/interface", r.Segment, 65536)
	if e != nil {
		return nil, no
	}
	var state struct {
		State    string `json:"state"`
		Link     string `json:"link"`
		Security string `json:"security-level"`
	}
	if json.Unmarshal(raw, &state) != nil || state.State != "up" || state.Link != "up" || state.Security != "private" {
		return nil, no
	}
	p, e := directLocalPrefix(dev, address)
	if e != nil || p != prefix {
		return nil, no
	}
	raw, e = directRegistryRCI(ctx, "show/ip/hotspot", "", inventoryLimit)
	if e != nil {
		return nil, no
	}
	rows, e := parseRegistryNativeHosts(raw)
	if e != nil {
		return nil, no
	}
	arp, e := nativeRead("/proc/net/arp", 65536)
	if e != nil || !strings.HasSuffix(arp, "\n") || !strings.HasPrefix(strings.Join(strings.Fields(strings.SplitN(arp, "\n", 2)[0]), " "), "IP address HW type Flags HW address Mask Device") {
		return nil, no
	}
	peers := parseDirectARP([]byte(arp), dev)
	return registryClients(r, prefix, address, rows, peers), nil
}

// Enrollment is a private VWARD file transaction, never a firmware write.
// Require independent current native observations for newly approved rows
// twice; a concurrent lease/address change requires a fresh attempt.
func enrollDirectRegistry(ctx context.Context, dir, expected string, raw []byte, prefix netip.Prefix, address netip.Addr, observe directRegistryObserver) (string, error) {
	no := errors.New("direct registry enrollment not approved or current")
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || expected != "none" && !digestOK(expected) || observe == nil {
		return "", no
	}
	next, e := parseDirectOwnerRegistry(raw, prefix, address)
	if e != nil {
		return "", e
	}
	var old *directOwnerRegistry
	path := filepath.Join(dir, filterpack.DirectRegistryFile)
	if expected == "none" {
		if _, e = os.Lstat(path); !os.IsNotExist(e) {
			return "", no
		}
	} else {
		existing, e := readDirectFile(path)
		if e != nil || fmt.Sprintf("%x", sha256.Sum256(existing)) != expected {
			return "", no
		}
		old, e = parseDirectOwnerRegistry(existing, prefix, address)
		if e != nil || !registryExtends(old, next) {
			return "", no
		}
	}
	newIDs := map[filtermeter.ID]string{}
	for id, mac := range next.approved {
		if old == nil || old.approved[id] == "" {
			newIDs[id] = mac
		}
	}
	if len(newIDs) > 0 {
		check := func() (map[filtermeter.ID]netip.Addr, error) {
			c, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			rows, e := observe(c, next, prefix, address)
			if e != nil || c.Err() != nil {
				return nil, no
			}
			found := map[filtermeter.ID]netip.Addr{}
			for a, row := range rows {
				if mac := newIDs[row.id]; mac != "" {
					if row.mac != mac || !registryUsableAddress(a, address, prefix) || next.relaySet[a] || found[row.id].IsValid() {
						return nil, no
					}
					found[row.id] = a
				}
			}
			if len(found) != len(newIDs) {
				return nil, no
			}
			return found, nil
		}
		first, e := check()
		if e != nil {
			return "", e
		}
		second, e := check()
		if e != nil {
			return "", e
		}
		for id, a := range first {
			if second[id] != a {
				return "", no
			}
		}
	}
	canonical, e := json.Marshal(next)
	if e != nil {
		return "", e
	}
	canonical = append(canonical, '\n')
	return filterpack.PublishDirectRegistry(dir, expected, canonical)
}

func directRegistryEnrollCLI(args []string, in io.Reader, out io.Writer) error {
	f := flag.NewFlagSet("filter-direct-registry-enroll", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	dir := f.String("dir", "", "owned private directory")
	expected := f.String("expected", "", "registry digest or none")
	consent := f.String("confirm", "", "CONFIRM_APPROVED_DEVICES")
	if f.Parse(args) != nil || f.NArg() != 0 || *dir == "" || *expected == "" || *consent != "CONFIRM_APPROVED_DEVICES" {
		return errors.New("explicit approved registry enrollment required")
	}
	raw, e := inventoryRead(in, 32768)
	if e != nil {
		return e
	}
	var prelim directOwnerRegistry
	if json.Unmarshal(raw, &prelim) != nil {
		return errors.New("invalid owner registry")
	}
	a, e := netip.ParseAddr(prelim.Address)
	if e != nil || !a.Is4() {
		return errors.New("IPv4 native registry address required")
	}
	prefix, e := directLocalPrefix(prelim.Interface, a)
	if e != nil {
		return e
	}
	r, e := parseDirectOwnerRegistry(raw, prefix, a)
	if e != nil {
		return e
	}
	digest, e := enrollDirectRegistry(context.Background(), *dir, *expected, raw, prefix, a, observeDirectRegistry)
	if e != nil {
		return e
	}
	// No names, MACs, addresses or query history in the command receipt.
	return json.NewEncoder(out).Encode(struct {
		Digest  string `json:"registry_digest"`
		Devices int    `json:"identities"`
	}{digest, len(r.Identities)})
}
