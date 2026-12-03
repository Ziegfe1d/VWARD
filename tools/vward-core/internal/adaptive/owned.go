package adaptive

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Owned: the names Autopodbor itself put into the group. Only these are ever taken out again
// (the shell engine kept the same list in adaptive-persist.txt; it is taken over once). A name
// the owner adds by hand is not here and is never removed.
type Owned struct {
	Path            string           `json:"-"`
	Names           map[string]*Name `json:"names"`
	EvidenceVersion int              `json:"evidence_version"`
	// Names the owner took out of the group (not Autopodbor): not put back for RefuseFor.
	Refused map[string]time.Time `json:"refused,omitempty"`
}

// RefuseFor: how long a name the owner took out stays out.
const RefuseFor = 30 * 24 * time.Hour

const probeEvidenceVersion = 1

type Name struct {
	DNSVia  string    `json:"dns_via,omitempty"` // independently confirmed DNS through the tunnel, identifies the tunnel
	Added   time.Time `json:"added"`
	Streak  int       `json:"streak"`            // direct checks in a row that opened
	LastOK  time.Time `json:"last_ok,omitempty"` // the last of them
	Checked time.Time `json:"checked,omitempty"` // the last check of any result
	// Why the name did not open directly, the last time it was seen («connect: timeout»,
	// «tls: reset», «http 451»): kept for the Panel and for the VPN's failover (ROADMAP 0a).
	Why string `json:"why,omitempty"`
	// Checks in a row that opened neither directly nor through a working VPN, and the last of
	// them: at the threshold the name leaves the group (the VPN gives it nothing).
	VPNFail     int       `json:"vpn_fail,omitempty"`
	LastVPNFail time.Time `json:"last_vpn_fail,omitempty"`
	CDN         string    `json:"cdn,omitempty"` // a content network's common name (SharedCDN)
	Ad          string    `json:"ad,omitempty"`  // an advert or a counter (AdName), the sandbox only
}

// Mark writes what the name itself tells (a content network's common name; an advert or a
// counter when ads is set) and says whether anything changed.
func (o *Owned) Mark(ads bool) bool {
	changed := false
	for h, n := range o.Names {
		cdn, ad := SharedCDN(h), ""
		if ads {
			ad = AdName(h)
		}
		if n.CDN != cdn || n.Ad != ad {
			n.CDN, n.Ad, changed = cdn, ad, true
		}
	}
	return changed
}

// Ads: the owned names marked as adverts or counters, sorted.
func (o *Owned) Ads() []string {
	var out []string
	for h, n := range o.Names {
		if n.Ad != "" {
			out = append(out, h)
		}
	}
	sort.Strings(out)
	return out
}

func LoadOwned(path string) (*Owned, error) {
	o := &Owned{Path: path, Names: map[string]*Name{}, Refused: map[string]time.Time{}}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return o, nil
	}
	if err != nil {
		return o, err
	}
	if err := json.Unmarshal(b, o); err != nil {
		return &Owned{Path: path, Names: map[string]*Name{}, Refused: map[string]time.Time{}}, err
	}
	o.Path = path
	if o.Names == nil {
		o.Names = map[string]*Name{}
	}
	if o.Refused == nil {
		o.Refused = map[string]time.Time{}
	}
	if o.EvidenceVersion < probeEvidenceVersion {
		// Old counters cannot distinguish real confirmations from HTTP 5xx
		// or a failed check judged against an invalid tunnel control.
		for _, n := range o.Names {
			if n != nil {
				n.Streak, n.LastOK, n.VPNFail, n.LastVPNFail = 0, time.Time{}, 0, time.Time{}
			}
		}
	}
	return o, nil
}

// ImportShell takes over the shell engine's list (one name a line): names still in the group.
func (o *Owned) ImportShell(path string, inGroup map[string]bool, now time.Time) int {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	n := 0
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		h := normalizeName(strings.TrimSpace(sc.Text()))
		if h == "" || !inGroup[h] || o.Names[h] != nil {
			continue
		}
		o.Names[h] = &Name{Added: now}
		n++
	}
	return n
}

// AdoptGroup: on the core's first start (no list of its own yet), every name already in the group
// is taken as Autopodbor's (owner 12.11.2026): a router that lived before - a new USB drive, the
// shell engine's list gone with it - keeps its old names under the same checks as the shell
// engine did (all of AdaptiveAuto, VWARD's own group), instead of leaving them in the VPN for good.
// Names added by hand after the first start are not taken.
func (o *Owned) AdoptGroup(inGroup map[string]bool, now time.Time) int {
	n := 0
	for h := range inGroup {
		// Only a name as Keenetic keeps it: another spelling would read as «taken out» next time.
		if normalizeName(h) != h || o.Names[h] != nil {
			continue
		}
		o.Names[h] = &Name{Added: now}
		n++
	}
	return n
}

// Save atomically (a cut power never leaves half a file).
func (o *Owned) Save() error {
	if err := os.MkdirAll(filepath.Dir(o.Path), 0o700); err != nil {
		return err
	}
	o.EvidenceVersion = max(o.EvidenceVersion, probeEvidenceVersion)
	b, _ := json.MarshalIndent(o, "", " ")
	tmp := o.Path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, o.Path)
}

// Forget names no longer in the group: the owner took them out (Autopodbor's own removals
// leave Names first). They are refused from now; the names forgotten are returned.
func (o *Owned) Forget(inGroup map[string]bool, now time.Time) []string {
	var out []string
	for h := range o.Names {
		if !inGroup[h] {
			delete(o.Names, h)
			if o.Refused == nil {
				o.Refused = map[string]time.Time{}
			}
			o.Refused[h] = now
			out = append(out, h)
		}
	}
	sort.Strings(out)
	return out
}

// StillRefused: the refused names whose time has not run out (the others are dropped), with
// the time left.
func (o *Owned) StillRefused(now time.Time) map[string]time.Duration {
	out := map[string]time.Duration{}
	for h, t := range o.Refused {
		if left := RefuseFor - now.Sub(t); left > 0 {
			out[h] = left
		} else {
			delete(o.Refused, h)
		}
	}
	return out
}

// Due: up to max owned names to check now, the longest unchecked first.
func (o *Owned) Due(now time.Time, every time.Duration, max int) []string {
	var out []string
	for h, n := range o.Names {
		if now.Sub(n.Checked) >= every {
			out = append(out, h)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := o.Names[out[i]].Checked, o.Names[out[j]].Checked
		if !a.Equal(b) {
			return a.Before(b)
		}
		return out[i] < out[j]
	})
	if len(out) > max {
		out = out[:max]
	}
	return out
}
