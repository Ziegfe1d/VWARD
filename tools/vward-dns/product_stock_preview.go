package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/miekg/dns"
	"golang.org/x/sys/unix"
)

// Native process ownership is an independent observation; a configured port
// number or a DNS reply alone cannot establish that stock ndnproxy owns it.
func frontNativeOwnerCLI(args []string, w io.Writer) error {
	if len(args) != 0 {
		return errors.New("unexpected arguments")
	}
	return json.NewEncoder(w).Encode(struct {
		Observed        bool `json:"native_port53_observed"`
		WriteAuthorized bool `json:"write_authorized"`
	}{Observed: observedFirmwareNativeDNS()})
}

type stockPreviewArgs struct {
	segment   string
	address   netip.Addr
	name      string
	transport string
	qtype     uint16
}

func parseStockPreview(args []string) (stockPreviewArgs, error) {
	no := errors.New("usage: front-lan-preview SEGMENT LAN-IPv4 PUBLIC-FQDN CONFIRM_DNS_QUERY SINGLE_SCOPE A|AAAA udp|tcp")
	if len(args) != 7 || args[3] != "CONFIRM_DNS_QUERY" || args[4] != "SINGLE_SCOPE" || !frontName(args[0]) {
		return stockPreviewArgs{}, no
	}
	addr, e := netip.ParseAddr(args[1])
	name := strings.TrimSuffix(strings.ToLower(args[2]), ".")
	_, numeric := netip.ParseAddr(name)
	if e != nil || !addr.Is4() || !addr.IsPrivate() || addr.String() != args[1] || numeric == nil || !validHost(name) || globalLocalName(name) || !strings.ContainsAny(name, "abcdefghijklmnopqrstuvwxyz") {
		return stockPreviewArgs{}, no
	}
	for _, suffix := range []string{"arpa", "invalid", "test", "example"} {
		if strings.HasSuffix(name, "."+suffix) {
			return stockPreviewArgs{}, no
		}
	}
	qt, ok := dns.StringToType[args[5]]
	if !ok || (qt != dns.TypeA && qt != dns.TypeAAAA) || (args[6] != "udp" && args[6] != "tcp") {
		return stockPreviewArgs{}, no
	}
	return stockPreviewArgs{segment: args[0], address: addr, name: dns.Fqdn(name), transport: args[6], qtype: qt}, nil
}

type stockPreviewResult struct {
	State                         string              `json:"state"`
	Reason                        string              `json:"reason,omitempty"`
	NativePort53InitiallyObserved bool                `json:"native_port53_initially_observed"`
	NativePort53Observed          bool                `json:"native_port53_observed"`
	NativeBindingVerified         bool                `json:"native_binding_verified"`
	NativeFallbackVerified        bool                `json:"native_fallback_verified"`
	FQDNHandoffVerified           bool                `json:"fqdn_handoff_verified"`
	PrivateZoneVerified           bool                `json:"private_zone_verified"`
	ClientPathVerified            bool                `json:"client_path_verified"`
	ClientIdentityVerified        bool                `json:"client_identity_verified"`
	CachePolicyIsolationVerified  bool                `json:"cache_policy_isolation_verified"`
	WriteAuthorized               bool                `json:"write_authorized"`
	Results                       []stockPreviewQuery `json:"queries"`
	NativeQuery                   *stockPreviewQuery  `json:"native_query,omitempty"`
	SameAddresses                 *bool               `json:"same_addresses,omitempty"`
	ScopeOnly                     bool                `json:"scope_only"`
	SelectedResolverPath          string              `json:"selected_resolver_path,omitempty"`
}
type stockPreviewQuery struct {
	Transport string `json:"transport"`
	Type      string `json:"type"`
	Rcode     int    `json:"rcode"`
	Answers   int    `json:"answers"`
}

// A diagnostic must not win the listener lock during recovery of an enrolled
// production front. Positive absence only: existing, malformed, symlinked,
// inaccessible or changed selection/store holds. Do not create the state dir
// or read private selection contents merely to prove absence.
func frontSelectionAbsentAt(dir string) bool {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || dir == "/" {
		return false
	}
	fd, e := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if e != nil {
		return false
	}
	defer unix.Close(fd)
	return frontSelectionAbsentFrom(fd, strings.TrimPrefix(dir, "/"), uint32(os.Geteuid()))
}

// Anchored traversal refuses every symlink or writable/unowned ancestor,
// including when a deeper private directory or missing store would otherwise
// hide the problem. Keep each parent fd and compare its observed child entry,
// inode and change times before claiming absence. No store is created.
func frontSelectionAbsentFrom(root int, relative string, uid uint32) bool {
	if relative == "" || relative == "." || filepath.IsAbs(relative) || filepath.Clean(relative) != relative {
		return false
	}
	parts := strings.Split(relative, "/")
	trusted := func(st unix.Stat_t) bool {
		return st.Mode&unix.S_IFMT == unix.S_IFDIR && st.Mode&0022 == 0 && st.Uid == uid
	}
	same := func(a, b unix.Stat_t) bool {
		return a.Dev == b.Dev && a.Ino == b.Ino && a.Mode == b.Mode && a.Uid == b.Uid && a.Gid == b.Gid && a.Ctim == b.Ctim && a.Mtim == b.Mtim
	}
	type observation struct {
		fd   int
		part string
		st   unix.Stat_t
	}
	var first unix.Stat_t
	if unix.Fstat(root, &first) != nil || !trusted(first) {
		return false
	}
	chain := []observation{{fd: root, st: first}}
	defer func() {
		for _, d := range chain[1:] {
			unix.Close(d.fd)
		}
	}()
	stable := func() bool {
		for i, d := range chain {
			var st unix.Stat_t
			if unix.Fstat(d.fd, &st) != nil || !trusted(st) || !same(d.st, st) {
				return false
			}
			if i > 0 {
				var entry unix.Stat_t
				if unix.Fstatat(chain[i-1].fd, d.part, &entry, unix.AT_SYMLINK_NOFOLLOW) != nil || !same(d.st, entry) {
					return false
				}
			}
		}
		return true
	}
	absent := func(parent int, name string) bool {
		var st unix.Stat_t
		return stable() && errors.Is(unix.Fstatat(parent, name, &st, unix.AT_SYMLINK_NOFOLLOW), unix.ENOENT) && stable() && errors.Is(unix.Fstatat(parent, name, &st, unix.AT_SYMLINK_NOFOLLOW), unix.ENOENT) && stable()
	}
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return false
		}
		parent := chain[len(chain)-1].fd
		var entry unix.Stat_t
		e := unix.Fstatat(parent, part, &entry, unix.AT_SYMLINK_NOFOLLOW)
		if errors.Is(e, unix.ENOENT) {
			return absent(parent, part)
		}
		if e != nil || !trusted(entry) {
			return false
		}
		fd, e := unix.Openat(parent, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if e != nil {
			return false
		}
		var opened unix.Stat_t
		if unix.Fstat(fd, &opened) != nil || !trusted(opened) || !same(entry, opened) {
			unix.Close(fd)
			return false
		}
		chain = append(chain, observation{fd: fd, part: part, st: opened})
	}
	d := chain[len(chain)-1]
	if d.st.Mode&07777 != 0700 {
		return false
	}
	return absent(d.fd, "selection")
}

func frontLANPreviewCLI(args []string, w io.Writer) (err error) {
	a, e := parseStockPreview(args)
	if e != nil {
		return e
	}
	result := stockPreviewResult{State: "hold", ScopeOnly: true, Results: []stockPreviewQuery{}}
	defer func() {
		if e := json.NewEncoder(w).Encode(result); err == nil && e != nil {
			err = e
		}
	}()
	if frontUpdateBarrier() {
		return errors.New("update barrier active")
	}
	if !frontSelectionAbsentAt(frontStateDir) {
		return errors.New("production front enrolled or enrollment unverified")
	}
	lock, e := frontLock("preview.lock")
	if e != nil {
		return e
	}
	defer lock.Close()
	if frontUpdateBarrier() {
		return errors.New("update barrier active")
	}
	if !frontSelectionAbsentAt(frontStateDir) {
		return errors.New("production front enrolled or enrollment unverified")
	}
	result.NativePort53InitiallyObserved = observedFirmwareNativeDNS()
	if !result.NativePort53InitiallyObserved {
		return errors.New("native DNS owner unverified")
	}
	signalCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(signalCtx, 90*time.Second)
	defer cancel()
	q := strings.TrimSuffix(a.name, ".")
	stamp := frontInputsStamp()
	var p nativeFrontObservation
	selection, e := scopePreviewNoDoH()
	if e != nil {
		return e
	}
	filter := newStockFrontFilterAtMode(frontFilterStore, frontStateDir, true)
	if e = filter.refresh(); e != nil || filter.snapshot().generation == "hold" {
		return errors.New("filter intent unverified")
	}
	filterGen := filter.snapshot().generation
	// Recheck exact saved intent and current owner before any outbound query.
	// This scope preview deliberately never calls the broad front builder:
	// no example.com health probe, all-service DoH bootstrap or hidden retry.
	gate := func() bool {
		if ctx.Err() != nil || frontUpdateBarrier() || !frontSelectionAbsentAt(frontStateDir) || stamp != frontInputsStamp() || !observedFirmwareNativeDNS() {
			return false
		}
		s, e := scopePreviewNoDoH()
		if e != nil || s != selection {
			return false
		}
		return scopePreviewFilterCurrent(filter, filterGen, a.name)
	}
	reobserve := func() bool {
		current, e := readNativeLANScopeFront(ctx, a.segment, a.address, q)
		return e == nil && frontSameNative(current, p) && current.LANAddress == p.LANAddress && current.LANDevice == p.LANDevice && current.ScopeQuery == p.ScopeQuery && current.ScopeDNSHash == p.ScopeDNSHash && gate()
	}
	// Establish the first complete scope inside the actual native query
	// admission. No earlier stale observation is used to authorize a wire
	// request. Candidate and final checks independently compare this frame.
	initial := func() bool {
		if !gate() {
			return false
		}
		current, e := readNativeLANScopeFront(ctx, a.segment, a.address, q)
		if e != nil || !gate() {
			return false
		}
		p = current
		if !scopeNativePreflightAllowed(p, q) {
			result.Reason = "protected_native_dns_exit_unverified"
			return false
		}
		return true
	}
	// One explicit local stock DNS request may itself mirror FQDN/cache or
	// trigger native recursion; it is not a bound external packet count.
	// No candidate query follows a private/alias/nonexistent reply.
	native, e := scopeNativeQuery(ctx, a, initial)
	if native != nil {
		result.NativeQuery = &stockPreviewQuery{Transport: a.transport, Type: dns.TypeToString[a.qtype], Rcode: native.Rcode, Answers: len(native.Answer)}
	}
	if e != nil {
		if result.Reason != "" {
			return errors.New(result.Reason)
		}
		return e
	}
	nativeSet, ok := scopePublicAddressSet(native, a.name, a.qtype)
	if !ok || len(nativeSet) == 0 {
		return errors.New("native public address response unverified")
	}
	// The sole candidate exchange checks a fresh complete native scope just
	// before it sends its exact qname on one bound exit. The local resolver
	// admits one request only. No fallback or other service's probes exist.
	d, e := buildScopedPreviewDispatch(ctx, p, a, reobserve)
	if e != nil {
		return e
	}
	defer d.close()
	result.SelectedResolverPath = "provider" // protected scopes were refused before native preflight
	live := &frontLive{}
	live.swap(d)
	r, e := runStockLANScopePreview(ctx, a, p.LANDevice, live, filter)
	live.hold()
	if r != nil {
		result.Results = append(result.Results, stockPreviewQuery{Transport: a.transport, Type: dns.TypeToString[a.qtype], Rcode: r.Rcode, Answers: len(r.Answer)})
	}
	if e != nil {
		return e
	}
	// This last check is a comparison-validity guard, not a way to undo a
	// request. Admission was independently checked at each actual exchange.
	if !reobserve() {
		return errors.New("native preview topology changed")
	}
	result.NativePort53Observed = true
	candidate, ok := scopePublicAddressSet(r, a.name, a.qtype)
	if !ok || len(candidate) == 0 {
		return errors.New("candidate public address response unverified")
	}
	same := equalPreviewAddresses(nativeSet, candidate)
	result.SameAddresses = &same
	result.State = "preview_only"
	return nil
}
