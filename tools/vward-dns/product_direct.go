package main

import (
	"bytes"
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
	mu      sync.Mutex
	path    string
	hash    [32]byte
	iface   string
	address netip.Addr
	expires time.Time
	clients map[netip.Addr]directClient
	relays  map[netip.Addr]bool
	checked time.Time
	valid   bool
	peers   map[netip.Addr]string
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
	no := errors.New("direct inventory requires an up local IPv4 LAN interface")
	if !address.Is4() || !address.IsPrivate() {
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
	if !found.IsValid() || found.Bits() < 16 || found.Bits() > 30 {
		return netip.Prefix{}, no
	}
	return found, nil
}
func parseDirectInventory(raw []byte, prefix netip.Prefix, address netip.Addr, now time.Time) (*directInventory, error) {
	no := errors.New("invalid private direct inventory")
	d := json.NewDecoder(bytes.NewReader(raw))
	if !uniqueTokens(d, 0) || d.Decode(new(any)) != io.EOF {
		return nil, no
	}
	var f directInventoryFile
	d = json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&f) != nil || f.Interface == "" || len(f.Interface) > 15 || f.Expires <= now.Unix() || f.Expires > now.Add(24*time.Hour).Unix() || len(f.Clients) < 1 || len(f.Clients) > 64 || len(f.Relays) > 64 {
		return nil, no
	}
	v := &directInventory{hash: sha256.Sum256(raw), iface: f.Interface, address: address, expires: time.Unix(f.Expires, 0), clients: map[netip.Addr]directClient{}, relays: map[netip.Addr]bool{}}
	valid := func(s string) (netip.Addr, bool) {
		a, e := netip.ParseAddr(s)
		if e != nil || !a.Is4() || !a.IsPrivate() || a == address || !prefix.Contains(a) || a == prefix.Masked().Addr() || !a.IsGlobalUnicast() {
			return a, false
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
	ids := map[filtermeter.ID]bool{}
	macs := map[string]bool{}
	for _, r := range f.Clients {
		a, ok := valid(r.Address)
		m, e := net.ParseMAC(r.MAC)
		if !ok || v.relays[a] || r.ID == 0 || ids[r.ID] || e != nil || len(m) != 6 || m[0]&1 != 0 || m.String() == "00:00:00:00:00:00" || macs[m.String()] || v.clients[a].id != 0 {
			return nil, no
		}
		ids[r.ID] = true
		macs[m.String()] = true
		v.clients[a] = directClient{r.ID, m.String()}
	}
	return v, nil
}
func loadDirectInventory(path string, address netip.Addr) (directPeerGate, error) {
	gate, _, e := loadDirectInventoryPinned(path, address)
	return gate, e
}
func loadDirectInventoryPinned(path string, address netip.Addr) (directPeerGate, string, error) {
	raw, e := readDirectFile(path)
	if e != nil {
		return nil, "", e
	}
	var f directInventoryFile
	if json.Unmarshal(raw, &f) != nil {
		return nil, "", errors.New("invalid direct inventory")
	}
	p, e := directLocalPrefix(f.Interface, address)
	if e != nil {
		return nil, "", e
	}
	d, e := parseDirectInventory(raw, p, address, time.Now())
	if e != nil {
		return nil, "", e
	}
	d.path = path
	return d.peer, fmt.Sprintf("%x", d.hash), nil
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
	r, known := d.clients[a]
	if !known || d.relays[a] || a == d.address || a.IsLoopback() || !now.Before(d.expires) {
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
		if e != nil {
			return false, 0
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
		for a := range d.clients {
			if !p.Contains(a) || localSet[a] {
				return false, 0
			}
		}
		d.valid = true
		f, e := os.Open("/proc/net/arp")
		if e == nil {
			b, er := io.ReadAll(io.LimitReader(f, 65537))
			f.Close()
			if er == nil && len(b) <= 65536 {
				d.peers = parseDirectARP(b, d.iface)
			}
		}
	}
	if !d.valid {
		return false, 0
	}
	// The inventory is explicit authorization to serve these addresses on this
	// LAN. Missing L2 or ingress proof remains unknown. UDP needs the kernel
	// socket bound to the exact approved interface, in addition to the source
	// address. A mismatched observed link-layer binding remains refused.
	observed := d.peers[a]
	if observed != "" && observed != r.mac {
		return false, 0
	}
	if !(transport.tcp || (transport.iface != "" && transport.iface == d.iface)) || observed == "" {
		return true, 0
	}
	return true, r.id
}
