package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filtermeter"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filterpack"
)

type directPeerGate func(netip.Addr, directTransportEvidence) (bool, filtermeter.ID)
type directClientRow struct {
	ID      filtermeter.ID `json:"id"`
	Address string         `json:"address"`
	MAC     string         `json:"mac"`
}
type directInventoryFile struct {
	Interface string            `json:"interface"`
	Expires   int64             `json:"expires"`
	Clients   []directClientRow `json:"clients"`
	Relays    []string          `json:"relays"`
}
type directClient struct {
	id  filtermeter.ID
	mac string
}
type directInventory struct {
	mu               sync.Mutex
	path             string
	hash             [32]byte
	iface            string
	ifindex          int
	address          netip.Addr
	prefix           netip.Prefix
	all              bool
	locals           map[netip.Addr]bool
	expires          time.Time
	clients          map[netip.Addr]directClient
	relays           map[netip.Addr]bool
	checked          time.Time
	valid            bool
	peers            map[netip.Addr]string
	registry         *directRegistryLive
	registrySnapshot *directRegistrySnapshot
}

func readDirectFile(path string) ([]byte, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errors.New("private direct inventory required")
	}
	f, n, e := filterpack.PrivateInput(filepath.Dir(path), filepath.Base(path), 32768)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	raw, e := io.ReadAll(io.LimitReader(f, 32769))
	if e != nil || len(raw) != n {
		return nil, errors.New("direct inventory changed")
	}
	return raw, nil
}
func directLocalPrefix(iface string, address netip.Addr) (netip.Prefix, error) {
	no := errors.New("direct inventory requires an up local LAN interface")
	if !directLANAddress(address) {
		return netip.Prefix{}, no
	}
	i, e := net.InterfaceByName(iface)
	if e != nil || i.Flags&net.FlagUp == 0 || i.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 || len(i.HardwareAddr) != 6 {
		return netip.Prefix{}, no
	}
	aa, e := i.Addrs()
	if e != nil {
		return netip.Prefix{}, no
	}
	var found netip.Prefix
	for _, a := range aa {
		p, e := netip.ParsePrefix(a.String())
		if e == nil && p.Addr() == address {
			if found.IsValid() {
				return netip.Prefix{}, no
			}
			found = p.Masked()
		}
	}
	if !found.IsValid() || (address.Is4() && (found.Bits() < 16 || found.Bits() > 30)) || (address.Is6() && found.Bits() != 64) {
		return netip.Prefix{}, no
	}
	return found, nil
}
func directLANAddress(a netip.Addr) bool {
	return a.IsValid() && a.Zone() == "" && !a.Is4In6() && a.IsGlobalUnicast() && (a.Is6() || a.IsPrivate())
}
func parseDirectInventory(raw []byte, prefix netip.Prefix, address netip.Addr, now time.Time) (*directInventory, error) {
	return parseDirectInventoryMode(raw, prefix, address, now, false)
}
func parseDirectInventoryMode(raw []byte, prefix netip.Prefix, address netip.Addr, now time.Time, all bool) (*directInventory, error) {
	no := errors.New("invalid private direct inventory")
	d := json.NewDecoder(bytes.NewReader(raw))
	if !uniqueTokens(d, 0) || d.Decode(new(any)) != io.EOF {
		return nil, no
	}
	var f directInventoryFile
	d = json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&f) != nil || f.Interface == "" || len(f.Interface) > 15 || f.Expires <= now.Unix() || f.Expires > now.Add(24*time.Hour).Unix() || (!all && len(f.Clients) < 1) || len(f.Clients) > 64 || len(f.Relays) > 64 {
		return nil, no
	}
	v := &directInventory{hash: sha256.Sum256(raw), iface: f.Interface, address: address, prefix: prefix, all: all, expires: time.Unix(f.Expires, 0), clients: map[netip.Addr]directClient{}, relays: map[netip.Addr]bool{}}
	valid := func(s string) (netip.Addr, bool) {
		a, e := netip.ParseAddr(s)
		if e != nil || !directLANAddress(a) || a.BitLen() != address.BitLen() || a == address || !prefix.Contains(a) || a == prefix.Masked().Addr() {
			return a, false
		}
		if a.Is6() {
			return a, true
		}
		b := a.As4()
		n := prefix.Masked().Addr().As4()
		for i := prefix.Bits(); i < 32; i++ {
			n[i/8] |= byte(1 << (7 - i%8))
		}
		return a, b != n
	}
	for _, s := range f.Relays {
		a, ok := valid(s)
		if !ok || v.relays[a] {
			return nil, no
		}
		v.relays[a] = true
	}
	ids := map[filtermeter.ID]string{}
	macs := map[string]filtermeter.ID{}
	for _, r := range f.Clients {
		a, ok := valid(r.Address)
		m, e := net.ParseMAC(r.MAC)
		if !ok || v.relays[a] || r.ID == 0 || e != nil || len(m) != 6 || m[0]&1 != 0 || m.String() == "00:00:00:00:00:00" || v.clients[a].id != 0 || (ids[r.ID] != "" && (a.Is4() || ids[r.ID] != m.String())) || (macs[m.String()] != 0 && (a.Is4() || macs[m.String()] != r.ID)) {
			return nil, no
		}
		ids[r.ID] = m.String()
		macs[m.String()] = r.ID
		v.clients[a] = directClient{r.ID, m.String()}
	}
	return v, nil
}
func loadDirectInventory(path string, address netip.Addr) (directPeerGate, error) {
	gate, _, e := loadDirectInventoryPinned(path, address)
	return gate, e
}
func loadDirectInventoryPinned(path string, address netip.Addr) (directPeerGate, string, error) {
	d, e := readPinnedDirectInventory(path, address)
	if e != nil {
		return nil, "", e
	}
	return d.peer, fmt.Sprintf("%x", d.hash), nil
}
func readPinnedDirectInventory(path string, address netip.Addr) (*directInventory, error) {
	return readPinnedDirectInventoryMode(path, address, false)
}
func readPinnedDirectInventoryMode(path string, address netip.Addr, all bool) (*directInventory, error) {
	raw, e := readDirectFile(path)
	if e != nil {
		return nil, e
	}
	var version struct {
		Schema int `json:"schema"`
	}
	if json.Unmarshal(raw, &version) == nil && version.Schema == 2 {
		if !all || !address.Is4() {
			return nil, errors.New("owner registry requires explicit IPv4 all-LAN scope")
		}
		var r directOwnerRegistry
		if json.Unmarshal(raw, &r) != nil {
			return nil, errors.New("invalid owner registry")
		}
		p, e := directLocalPrefix(r.Interface, address)
		if e != nil {
			return nil, e
		}
		approved, e := parseDirectOwnerRegistry(raw, p, address)
		if e != nil {
			return nil, e
		}
		i, e := net.InterfaceByName(approved.Interface)
		if e != nil || i.Index <= 0 {
			return nil, errors.New("registry interface identity unverified")
		}
		l := &directRegistryLive{registry: approved, prefix: p, address: address, observe: observeDirectRegistry}
		if e = l.refresh(context.Background(), time.Now()); e != nil {
			return nil, e
		}
		return &directInventory{path: path, hash: sha256.Sum256(raw), iface: approved.Interface, ifindex: i.Index, address: address, prefix: p, all: true, relays: approved.relaySet, registry: l}, nil
	}
	var f directInventoryFile
	if json.Unmarshal(raw, &f) != nil {
		return nil, errors.New("invalid direct inventory")
	}
	p, e := directLocalPrefix(f.Interface, address)
	if e != nil {
		return nil, e
	}
	d, e := parseDirectInventoryMode(raw, p, address, time.Now(), all)
	if e != nil {
		return nil, e
	}
	d.path = path
	i, e := net.InterfaceByName(d.iface)
	if e != nil || i.Index <= 0 {
		return nil, errors.New("direct interface identity unverified")
	}
	d.ifindex = i.Index
	return d, nil
}

// Both families must refer to the same admitted LAN interface and the same
// opaque ID must always map to the same MAC across both inventories. This
// does not infer a v6 identity from the v4 address or MAC alone: each request
// still requires that family's current observed neighbor and socket proof.
func consistentDirectPair(a, b *directInventory) bool {
	if a == nil || b == nil || a.registry != nil || b.registry != nil || a.iface != b.iface || !a.address.Is4() || !b.address.Is6() {
		return false
	}
	ids := map[filtermeter.ID]string{}
	macs := map[string]filtermeter.ID{}
	for _, d := range []*directInventory{a, b} {
		for _, r := range d.clients {
			if (ids[r.id] != "" && ids[r.id] != r.mac) || (macs[r.mac] != 0 && macs[r.mac] != r.id) {
				return false
			}
			ids[r.id] = r.mac
			macs[r.mac] = r.id
		}
	}
	return len(ids) <= 64
}
func loadDirectPair(p4 string, a4 netip.Addr, p6 string, a6 netip.Addr) (directPeerGate, string, string, error) {
	a, e := readPinnedDirectInventory(p4, a4)
	if e != nil {
		return nil, "", "", e
	}
	b, e := readPinnedDirectInventory(p6, a6)
	if e != nil {
		return nil, "", "", e
	}
	if !consistentDirectPair(a, b) {
		return nil, "", "", errors.New("dual-family direct inventory identity unverified")
	}
	digest := directInventoryDigest(a, b, false)
	return func(p netip.Addr, transport directTransportEvidence) (bool, filtermeter.ID) {
		if p.Is4() {
			return a.peer(p, transport)
		}
		if p.Is6() && !p.Is4In6() {
			return b.peer(p, transport)
		}
		return false, 0
	}, digest, a.iface, nil
}

// Only the bounded independently observed ARP table can corroborate an owner
// binding. Duplicate or malformed matching entries are unknown, not guessed.
func parseDirectARP(raw []byte, iface string) map[netip.Addr]string {
	out := map[netip.Addr]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		f := strings.Fields(line)
		if len(f) != 6 || f[5] != iface {
			continue
		}
		a, e := netip.ParseAddr(f[0])
		if e != nil || !a.Is4() {
			continue
		}
		flags, e := strconv.ParseUint(f[2], 0, 32)
		m, me := net.ParseMAC(f[3])
		if e != nil || flags&2 == 0 || me != nil || len(m) != 6 || m[0]&1 != 0 || f[1] != "0x1" {
			out[a] = ""
			continue
		}
		if _, seen := out[a]; seen {
			out[a] = ""
		} else {
			out[a] = m.String()
		}
	}
	return out
}
func (d *directInventory) peer(a netip.Addr, transport directTransportEvidence) (bool, filtermeter.ID) {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now()
	if d.relays[a] || a == d.address || a.IsLoopback() || d.registry == nil && !now.Before(d.expires) {
		return false, 0
	}
	if d.all && !d.strictTransport(a, transport) {
		return false, 0
	}
	if d.registry != nil {
		snap := d.registry.currentWithRefresh(now, d.valid)
		if snap != d.registrySnapshot {
			d.registrySnapshot = snap
			d.clients = nil
			if snap != nil {
				d.clients = snap.clients
			}
			// Address refresh is independent of neighbor refresh. Never use the
			// old cached L2 evidence to authorize a new address.
			d.checked = time.Time{}
		}
	}
	r, known := d.clients[a]
	if !known && !d.all {
		return false, 0
	}
	if d.checked.IsZero() || now.Sub(d.checked) >= 2*time.Second || now.Before(d.checked) {
		d.checked = now
		d.valid = false
		d.peers = nil
		raw, e := readDirectFile(d.path)
		if e != nil || sha256.Sum256(raw) != d.hash {
			return false, 0
		}
		p, e := directLocalPrefix(d.iface, d.address)
		if e != nil || (d.all && p != d.prefix) {
			return false, 0
		}
		if d.ifindex > 0 {
			i, e := net.InterfaceByName(d.iface)
			if e != nil || i.Index != d.ifindex {
				return false, 0
			}
		}
		locals, e := net.InterfaceAddrs()
		if e != nil {
			return false, 0
		}
		localSet := map[netip.Addr]bool{}
		for _, l := range locals {
			if ip, e := netip.ParsePrefix(l.String()); e == nil {
				localSet[ip.Addr().Unmap()] = true
			}
		}
		d.locals = localSet
		for a := range d.clients {
			if !p.Contains(a) || localSet[a] {
				return false, 0
			}
		}
		d.valid = true
		if d.address.Is6() {
			d.peers = readDirectNDP(d.iface)
		} else {
			f, e := os.Open("/proc/net/arp")
			if e == nil {
				b, er := io.ReadAll(io.LimitReader(f, 65537))
				f.Close()
				if er == nil && len(b) <= 65536 {
					d.peers = parseDirectARP(b, d.iface)
				}
			}
		}
	}
	if !d.valid || (d.all && d.locals[a]) {
		return false, 0
	}
	if d.registry != nil && !known {
		// The first valid request after a long idle period may arrive with an
		// expired snapshot. Now that registry ownership and LAN are current,
		// permit the bounded asynchronous refresh; this request stays unknown.
		_ = d.registry.current(now)
	}
	if !known {
		return true, 0
	}
	// The inventory is explicit authorization to serve these addresses on this
	// LAN. Missing L2 or ingress proof remains unknown. UDP needs the kernel
	// per-packet index or socket bound to the approved interface, in addition to source
	// address. A mismatched observed link-layer binding remains refused.
	observed := d.peers[a]
	if observed != "" && observed != r.mac {
		return false, 0
	}
	if !(transport.tcp || (transport.iface != "" && transport.iface == d.iface) || (d.ifindex > 0 && transport.index == d.ifindex)) || observed == "" {
		return true, 0
	}
	return true, r.id
}

// The explicit all-LAN gate admits a source only on the exact bound interface,
// with a unicast address inside the unchanged admitted local prefix. Device
// identity is a separate assertion; no inventory match means base filter only.
func (d *directInventory) strictTransport(a netip.Addr, tr directTransportEvidence) bool {
	if !directLANAddress(a) || a.BitLen() != d.address.BitLen() || !d.prefix.Contains(a) || a == d.prefix.Masked().Addr() || a == d.address || d.ifindex <= 0 {
		return false
	}
	if a.Is4() {
		b := a.As4()
		n := d.prefix.Masked().Addr().As4()
		for i := d.prefix.Bits(); i < 32; i++ {
			n[i/8] |= byte(1 << (7 - i%8))
		}
		if b == n {
			return false
		}
	}
	if tr.index > 0 && tr.index != d.ifindex {
		return false
	}
	if tr.iface != "" && tr.iface != d.iface {
		return false
	}
	if tr.tcp {
		return tr.iface == d.iface
	}
	return tr.index == d.ifindex || tr.iface == d.iface
}
func loadDirectAll(p4 string, a4 netip.Addr, p6 string, a6 netip.Addr) (directPeerGate, string, string, error) {
	a, e := readPinnedDirectInventoryMode(p4, a4, true)
	if e != nil {
		return nil, "", "", e
	}
	a.all = true
	var b *directInventory
	if a6.IsValid() {
		if a.registry != nil {
			return nil, "", "", errors.New("native IPv6 registry identity source unverified")
		}
		b, e = readPinnedDirectInventoryMode(p6, a6, true)
		if e != nil {
			return nil, "", "", e
		}
		if !consistentDirectPair(a, b) {
			return nil, "", "", errors.New("all-LAN inventory mismatch")
		}
		b.all = true
	}
	return func(p netip.Addr, tr directTransportEvidence) (bool, filtermeter.ID) {
		if p.Is4() {
			return a.peer(p, tr)
		}
		if b != nil && p.Is6() && !p.Is4In6() {
			return b.peer(p, tr)
		}
		return false, 0
	}, directInventoryDigest(a, b, true), a.iface, nil
}

// The profile writer and global listener must address the same exact admitted
// inventory. All-LAN and paired-family scopes are distinct from legacy v4.
func directInventoryDigest(a, b *directInventory, all bool) string {
	if a == nil {
		return ""
	}
	if b == nil && !all {
		return fmt.Sprintf("%x", a.hash)
	}
	if b != nil && !consistentDirectPair(a, b) {
		return ""
	}
	h := sha256.New()
	if all {
		h.Write([]byte("VWARD-ALL-LAN-V1\n"))
	} else {
		h.Write([]byte("VWARD-DUAL-INVENTORY-V1\n"))
	}
	h.Write(a.hash[:])
	if b != nil {
		h.Write(b.hash[:])
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}
func directProfileIdentity(a, b *directInventory, all bool, id filtermeter.ID) string {
	digest := directInventoryDigest(a, b, all)
	if digest == "" || id == 0 {
		return ""
	}
	for _, v := range []*directInventory{a, b} {
		if v != nil {
			if v.registry != nil && v.registry.registry.approved[id] != "" {
				return digest
			}
			for _, row := range v.clients {
				if row.id == id {
					return digest
				}
			}
		}
	}
	return ""
}
