package filtercmd

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// Read the public, owner-controlled service inventory without accepting a
// symlink, FIFO, truncated file or an inventory modifiable by another UID.
func readIntentInventory(path string) ([]byte, error) {
	no := errors.New("service inventory unverified")
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, no
	}
	fd, e := unix.Open(path, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if e != nil {
		return nil, no
	}
	f := os.NewFile(uintptr(fd), "service inventory")
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0022 != 0 || int(st.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
		return nil, no
	}
	raw, e := io.ReadAll(io.LimitReader(f, serviceMapLimit+1))
	if e != nil || len(raw) > serviceMapLimit {
		return nil, no
	}
	return raw, nil
}

func intentDigest(raw []byte) string { b := sha256.Sum256(raw); return hex.EncodeToString(b[:]) }

// Compile the actual saved CGI intent and the same catalog immediately before
// constructing scoped DNS clients. Entire selected service must fit the
// independently admitted scope; never silently truncate shared or excluded
// domains. Bootstrap is restricted to the already admitted resolver path and
// only contacted once all inputs and scope relationships have been validated.
func compileSavedIntent(raw, cat, inventory []byte, eligible func(string) bool, bootstrap func(string) (netip.Addr, error)) ([]byte, error) {
	no := errors.New("saved DoH assignment or complete service scope unverified")
	if len(raw) == 0 || len(raw) > 49152 || raw[len(raw)-1] != '\n' || eligible == nil || bootstrap == nil {
		return nil, no
	}
	revision, addresses, e := loadCatalogSnapshot(cat)
	if e != nil {
		return nil, no
	}
	rows := strings.Split(string(raw[:len(raw)-1]), "\n")
	head := strings.Split(rows[0], "\t")
	if len(head) != 2 || head[0] != "VWARD_DOH_INTENT_V1" || len(rows) > 65 {
		return nil, no
	}
	gen, e := strconv.ParseUint(head[1], 10, 32)
	if e != nil || gen == 0 || gen > 99999999 || strconv.FormatUint(gen, 10) != head[1] {
		return nil, no
	}
	if len(inventory) == 0 || len(inventory) > serviceMapLimit {
		return nil, no
	}
	scan := json.NewDecoder(bytes.NewReader(inventory))
	if !unambiguousPlan(scan, 0) || scan.Decode(new(any)) != io.EOF {
		return nil, no
	}
	var list struct {
		Schema   int `json:"schema"`
		Services []struct {
			ID      string   `json:"id"`
			Domains []string `json:"domains"`
		} `json:"services"`
	}
	if json.Unmarshal(inventory, &list) != nil || list.Schema != 1 || len(list.Services) < 1 || len(list.Services) > 512 {
		return nil, no
	}
	byID := map[string][]string{}
	owners := map[string]map[string]bool{}
	for _, s := range list.Services {
		if !serviceName.MatchString(s.ID) || byID[s.ID] != nil || len(s.Domains) == 0 || len(s.Domains) > 1024 {
			return nil, no
		}
		byID[s.ID] = s.Domains
		for _, d := range s.Domains {
			if hostname(d) != d || !validName(d) {
				return nil, no
			}
			if owners[d] == nil {
				owners[d] = map[string]bool{}
			}
			if owners[d][s.ID] {
				return nil, no
			}
			owners[d][s.ID] = true
		}
	}
	doc := serviceMapDocument{Schema: 1, CatalogRevision: revision, CatalogSHA256: intentDigest(cat), IntentGeneration: gen, IntentSHA256: intentDigest(raw), InventorySHA256: intentDigest(inventory)}
	selected := map[string]bool{}
	used := map[string]bool{}
	total := 0
	for _, r := range rows[1:] {
		f := strings.Split(r, "\t")
		if len(f) != 3 || selected[f[0]] || addresses[f[1]] == "" || len(byID[f[0]]) == 0 || len(byID[f[0]]) > 64 {
			return nil, no
		}
		switch f[2] {
		case "auto", "vpn", "isp", "wait":
		default:
			return nil, no
		}
		selected[f[0]] = true
		used[f[1]] = true
		for _, d := range byID[f[0]] {
			if !eligible(d) {
				return nil, no
			}
			total++
			if total > 1024 {
				return nil, no
			}
			for other, ids := range owners {
				if d != other && !strings.HasSuffix(d, "."+other) && !strings.HasSuffix(other, "."+d) {
					continue
				}
				for id := range ids {
					if id != f[0] {
						return nil, no
					}
				}
			}
		}
		doc.Bindings = append(doc.Bindings, serviceBinding{ID: f[0], Server: f[1], Mode: f[2], Domains: byID[f[0]]})
	}
	// Bind endpoint ordering to first occurrence in validated intent, not map order.
	hosts := map[string]netip.Addr{}
	for _, b := range doc.Bindings {
		if !used[b.Server] {
			continue
		}
		delete(used, b.Server)
		u, e := parseScopedURL(addresses[b.Server])
		if e != nil {
			return nil, no
		}
		host := u.Hostname()
		ip, ok := hosts[host]
		if !ok {
			ip, e = bootstrap(host)
			if e != nil {
				return nil, errors.New("selected DoH bootstrap failed")
			}
			hosts[host] = ip
		}
		if _, e = parseScopedEndpoint(addresses[b.Server], ip.String()); e != nil {
			return nil, no
		}
		doc.Servers = append(doc.Servers, serviceEndpoint{ID: b.Server, URL: addresses[b.Server], Bootstrap: ip.String()})
	}
	output, e := json.Marshal(doc)
	if e != nil || len(output) > serviceMapLimit {
		return nil, no
	}
	return output, nil
}

// OpenIntentServicePlan constructs the shipped process's own clients from the
// immutable bytes of the actual persisted intent, resolver catalog and trusted
// service inventory. Re-read all three after bootstrap to detect changes; a
// stale generation is never handed to the listener.
func OpenIntentServicePlan(intent, catalog, inventory string, eligible func(string) bool, tlsConfig *tls.Config, dial DialContext, bootstrap func(string) (netip.Addr, error)) (*ServicePlan, int, error) {
	if tlsConfig == nil || tlsConfig.InsecureSkipVerify || dial == nil || eligible == nil || bootstrap == nil {
		return nil, 0, errors.New("scoped DoH admission inputs unverified")
	}
	a, e := boundedPrivateFile(intent)
	if e != nil {
		return nil, 0, e
	}
	b, e := boundedPrivateFile(catalog)
	if e != nil {
		return nil, 0, e
	}
	c, e := readIntentInventory(inventory)
	if e != nil {
		return nil, 0, e
	}
	plan, e := compileSavedIntent(a, b, c, eligible, bootstrap)
	if e != nil {
		return nil, 0, e
	}
	aa, e := boundedPrivateFile(intent)
	if e != nil || !bytes.Equal(a, aa) {
		return nil, 0, errors.New("DoH intent changed")
	}
	bb, e := boundedPrivateFile(catalog)
	if e != nil || !bytes.Equal(b, bb) {
		return nil, 0, errors.New("DoH catalog changed")
	}
	cc, e := readIntentInventory(inventory)
	if e != nil || !bytes.Equal(c, cc) {
		return nil, 0, errors.New("service inventory changed")
	}
	return openServicePlanBytes(plan, eligible, tlsConfig, dial)
}

// SavedIntentSelection is a structure-only eligibility check: no DNS or TLS
// traffic, no persisted plan, and no authority to alter native routes.
func SavedIntentSelection(intent, catalog, inventory string, eligible func(string) bool) (string, error) {
	a, e := boundedPrivateFile(intent)
	if e != nil {
		return "", e
	}
	b, e := boundedPrivateFile(catalog)
	if e != nil {
		return "", e
	}
	c, e := readIntentInventory(inventory)
	if e != nil {
		return "", e
	}
	raw, e := compileSavedIntent(a, b, c, eligible, func(string) (netip.Addr, error) { return netip.MustParseAddr("192.0.2.1"), nil })
	if e != nil {
		return "", e
	}
	var doc serviceMapDocument
	if json.Unmarshal(raw, &doc) != nil {
		return "", errors.New("invalid selection")
	}
	return selectedIntentDigest(doc), nil
}
func selectedIntentDigest(doc serviceMapDocument) string {
	return intentDigest([]byte(doc.IntentSHA256 + "\n" + doc.CatalogSHA256 + "\n" + doc.InventorySHA256 + "\n"))
}

// CurrentIntentDigest is an exact byte comparison against an already checked
// live selection: cheap bounded input reads, no repeated catalog parsing or
// DNS queries. A different digest never authorizes reuse of an old plan.
func CurrentIntentDigest(intent, catalog, inventory string) (string, error) {
	a, e := boundedPrivateFile(intent)
	if e != nil {
		return "", e
	}
	b, e := boundedPrivateFile(catalog)
	if e != nil {
		return "", e
	}
	c, e := readIntentInventory(inventory)
	if e != nil {
		return "", e
	}
	return selectedIntentDigest(serviceMapDocument{IntentSHA256: intentDigest(a), CatalogSHA256: intentDigest(b), InventorySHA256: intentDigest(c)}), nil
}

// NativeServiceScope is a configuration admission result, never a packet-path
// proof. A mixed service cannot be split across native exits; ambiguous domain
// ownership and exclusions are still refused by compileSavedIntent.
type NativeServiceScope struct {
	ID, Mode, Exit string
}

// SavedIntentNativeScopes independently classifies each complete selected
// service against the currently read native protected domains. It performs no
// DNS or TLS traffic, and never authorizes a route write. "mixed" requires
// explicit whole-service remediation; it is not a WAN fallback.
func SavedIntentNativeScopes(intent, catalog, inventory string, zones []string) (string, []NativeServiceScope, error) {
	a, e := boundedPrivateFile(intent)
	if e != nil {
		return "", nil, e
	}
	b, e := boundedPrivateFile(catalog)
	if e != nil {
		return "", nil, e
	}
	c, e := readIntentInventory(inventory)
	if e != nil {
		return "", nil, e
	}
	raw, e := compileSavedIntent(a, b, c, func(string) bool { return true }, func(string) (netip.Addr, error) { return netip.MustParseAddr("192.0.2.1"), nil })
	if e != nil {
		return "", nil, e
	}
	var doc serviceMapDocument
	if json.Unmarshal(raw, &doc) != nil {
		return "", nil, errors.New("invalid selection")
	}
	out, e := nativeScopesForDocument(doc, zones)
	if e != nil {
		return "", nil, e
	}
	// No classification of stale bytes may reach the caller.
	aa, e := boundedPrivateFile(intent)
	if e != nil || !bytes.Equal(a, aa) {
		return "", nil, errors.New("DoH intent changed")
	}
	bb, e := boundedPrivateFile(catalog)
	if e != nil || !bytes.Equal(b, bb) {
		return "", nil, errors.New("DoH catalog changed")
	}
	cc, e := readIntentInventory(inventory)
	if e != nil || !bytes.Equal(c, cc) {
		return "", nil, errors.New("service inventory changed")
	}
	return selectedIntentDigest(doc), out, nil
}

func nativeScopesForDocument(doc serviceMapDocument, zones []string) ([]NativeServiceScope, error) {
	for _, z := range zones {
		if hostname(z) != z || !validName(z) {
			return nil, errors.New("invalid native scope")
		}
	}
	var out []NativeServiceScope
	for _, s := range doc.Bindings {
		vpn, wan, ambiguous := false, false, false
		for _, d := range s.Domains {
			inside, overlaps := false, false
			for _, z := range zones {
				if d == z || strings.HasSuffix(d, "."+z) {
					inside = true
				}
				if strings.HasSuffix(z, "."+d) {
					overlaps = true
				}
			}
			if inside {
				vpn = true
			} else if overlaps {
				ambiguous = true
			} else {
				wan = true
			}
		}
		exit := "mixed"
		if !ambiguous && vpn && !wan {
			exit = "vpn"
		}
		if !ambiguous && wan && !vpn {
			exit = "isp"
		}
		out = append(out, NativeServiceScope{ID: s.ID, Mode: s.Mode, Exit: exit})
	}
	return out, nil
}
