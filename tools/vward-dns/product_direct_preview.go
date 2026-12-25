package main

// One-shot observation for a possible direct LAN listener. No bind, no route
// lookup to external hosts, no persistence, no firmware read/write, no claim of
// network coverage. An unoccupied port *observation* is not authority to bind.
import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
)

const max53Table = 512 * 1024

type port53Observation struct {
	Wildcard  int `json:"wildcard"`
	Candidate int `json:"candidate"`
	Other     int `json:"other"`
}
type directPreviewInput struct {
	iface string
	addr  netip.Addr
}
type directPreviewResult struct {
	Schema             int                           `json:"schema"`
	Admission          string                        `json:"admission"`
	Reason             string                        `json:"reason"`
	Candidate          string                        `json:"candidate"`
	Transports         map[string]*port53Observation `json:"sockets53"`
	ClientPathVerified bool                          `json:"client_path_verified"`
	NativeFQDNVerified bool                          `json:"native_fqdn_verified"`
	CanApply           bool                          `json:"can_apply"`
	WriteAuthorized    bool                          `json:"write_authorized"`
	NativeLocalOwned   bool                          `json:"native_local_owned"`
	Redirect           *directRedirectObservation    `json:"redirect_observation,omitempty"`
}

func scan53(r io.Reader, v6 bool, candidate netip.Addr, order binary.ByteOrder) (port53Observation, error) {
	var o port53Observation
	no := errors.New("socket table not usable")
	raw, e := io.ReadAll(io.LimitReader(r, max53Table+1))
	if e != nil || len(raw) > max53Table || len(raw) == 0 || raw[len(raw)-1] != '\n' {
		return o, no
	}
	sc := bufio.NewScanner(bytes.NewReader(raw))
	if !sc.Scan() {
		return o, no
	}
	hdr := strings.Fields(sc.Text())
	if len(hdr) < 4 || hdr[0] != "sl" || hdr[1] != "local_address" || hdr[2] != "rem_address" && hdr[2] != "remote_address" || hdr[3] != "st" {
		return o, no
	}
	n := 4
	if v6 {
		n = 16
	}
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 4 || !strings.HasSuffix(f[0], ":") {
			return port53Observation{}, no
		}
		if _, e = strconv.ParseUint(strings.TrimSuffix(f[0], ":"), 10, 32); e != nil {
			return port53Observation{}, no
		}
		ip, port, ok := strings.Cut(f[1], ":")
		if !ok || len(ip) != 2*n || len(port) != 4 {
			return port53Observation{}, no
		}
		// proc/net/{tcp,udp}{,6} renders each native-endian 32-bit address word
		// in hex, unlike its port. Handle both MIPS byte orders, not just amd64.
		p, e := strconv.ParseUint(port, 16, 16)
		if e != nil {
			return port53Observation{}, no
		}
		var words [16]byte
		b, e := hex.DecodeString(ip)
		if e != nil {
			return port53Observation{}, no
		}
		if p != 53 {
			continue
		}
		for i := 0; i < n; i += 4 {
			order.PutUint32(words[i:i+4], binary.BigEndian.Uint32(b[i:i+4]))
		}
		a, _ := netip.AddrFromSlice(words[:n])
		a = a.Unmap()
		switch {
		case a.IsUnspecified():
			o.Wildcard++
		case candidate.IsValid() && a == candidate.Unmap():
			o.Candidate++
		default:
			o.Other++
		}
	}
	if e = sc.Err(); e != nil {
		return port53Observation{}, no
	}
	return o, nil
}
func observe53(v6 bool, a netip.Addr, proto string) (port53Observation, error) {
	f, e := os.Open("/proc/net/" + proto)
	if e != nil {
		return port53Observation{}, e
	}
	defer f.Close()
	return scan53(f, v6, a, binary.NativeEndian)
}
func candidateAssignment(name string, a netip.Addr) (string, error) {
	ifs, e := net.Interfaces()
	if e != nil || len(ifs) > 256 {
		return "unverified", errors.New("interface inventory unavailable")
	}
	seen, chosen := 0, false
	for _, iface := range ifs {
		aa, e := iface.Addrs()
		if e != nil || len(aa) > 512 {
			return "unverified", errors.New("address inventory unavailable")
		}
		for _, address := range aa {
			prefix, e := netip.ParsePrefix(address.String())
			if e != nil {
				return "unverified", errors.New("address format unverified")
			}
			if prefix.Addr().Unmap() == a {
				seen++
				if iface.Name == name && iface.Flags&net.FlagUp != 0 && iface.Flags&net.FlagLoopback == 0 {
					chosen = true
				}
			}
		}
	}
	switch {
	case seen == 0:
		return "not_assigned", nil
	case seen == 1 && chosen:
		return "unique_up", nil
	default:
		return "ambiguous_or_inactive", nil
	}
}
func evaluateDirectPreview(c directPreviewInput, read func(bool, netip.Addr, string) (port53Observation, error), assigned func(string, netip.Addr) (string, error)) directPreviewResult {
	o := directPreviewResult{Schema: 1, Admission: "hold", Candidate: "not_selected", Transports: map[string]*port53Observation{}}
	incomplete, overlap := false, false
	for _, k := range []string{"udp", "tcp", "udp6", "tcp6"} {
		v6 := strings.HasSuffix(k, "6")
		v, e := read(v6, c.addr, k)
		if e != nil {
			incomplete = true
			o.Transports[k] = nil
			continue
		}
		o.Transports[k] = &v
		// Even if a wildcard is device-bound or a v6 wildcard is v6-only, proc
		// does not prove its bind options. Never infer that a v4 endpoint is free.
		sameFamily := !c.addr.IsValid() || v6 == c.addr.Is6() || v6 && c.addr.Is4()
		overlap = overlap || (v.Wildcard > 0 && sameFamily) || v.Candidate > 0
	}
	if c.addr.IsValid() {
		var err error
		o.Candidate, err = assigned(c.iface, c.addr)
		if err != nil {
			o.Candidate = "unverified"
		}
	}
	switch {
	case incomplete:
		o.Reason = "socket_inventory_incomplete"
	case overlap:
		o.Reason = "port53_overlap_observed"
	case !c.addr.IsValid():
		o.Reason = "no_candidate_selected"
	case o.Candidate != "unique_up":
		o.Reason = "candidate_not_unique_on_up_interface"
	default:
		o.Reason = "traffic_and_native_learning_unverified"
	}
	return o
}
func directPreviewCLI(args []string, w io.Writer) error {
	f := flag.NewFlagSet("front-direct-preview", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	iface := f.String("interface", "", "existing LAN interface")
	address := f.String("address", "", "existing secondary private address")
	if e := f.Parse(args); e != nil {
		return e
	}
	if f.NArg() != 0 || (*iface == "") != (*address == "") {
		return errors.New("supply both interface and existing private address, or neither")
	}
	var c directPreviewInput
	if *iface != "" {
		a, e := netip.ParseAddr(*address)
		if e != nil || !a.IsPrivate() || a.Is4In6() || a.Zone() != "" || a.IsLoopback() || a.IsLinkLocalUnicast() || len(*iface) > 15 || !frontName(*iface) {
			return errors.New("invalid interface or private LAN address")
		}
		c = directPreviewInput{*iface, a}
	}
	o := evaluateDirectPreview(c, observe53, candidateAssignment)
	o.NativeLocalOwned = observedFirmwareNativeDNS()
	v := observeDirectRedirect(nativeRead)
	o.Redirect = &v
	return json.NewEncoder(w).Encode(o)
}
