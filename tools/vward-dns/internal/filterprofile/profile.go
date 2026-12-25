// Package filterprofile assesses externally obtained snapshots. It never installs
// rules, downloads a list, or changes the running policy. No list data is bundled.
package filterprofile

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/dnsfilter"
	"io"
	"sort"
	"strings"
)

type Limits struct{ InputBytes, Rules, RuleBytes int }
type Source struct{ ID, Format, Digest string }
type Candidate struct {
	source          Source
	names           map[string]struct{}
	normalizedBytes int
}

func (c *Candidate) Source() Source   { return c.source }
func (c *Candidate) PolicyBytes() int { return c.normalizedBytes }
func (c *Candidate) Unique() int      { return len(c.names) }
func (c *Candidate) kind() string {
	if c.source.Format == "domains-suffix" || c.source.Format == "adblock-domain-anchor" {
		return "suffix"
	}
	return "exact"
}
func (c *Candidate) Rules() string {
	keys := make([]string, 0, len(c.names))
	for n := range c.names {
		keys = append(keys, n)
	}
	sort.Strings(keys)
	var out strings.Builder
	out.Grow(c.normalizedBytes)
	for _, n := range keys {
		fmt.Fprintf(&out, "block %s %s\n", c.kind(), n)
	}
	return out.String()
}

// Digest must come from the selected, independently staged manifest, not from
// simply hashing a just-fetched body and using that hash as its own proof.
func Inspect(s Source, r io.Reader, l Limits) (*Candidate, error) {
	if s.ID == "" || s.Format != "hosts-exact" && s.Format != "domains-suffix" && s.Format != "adblock-domain-anchor" || len(s.Digest) != 64 || l.InputBytes <= 0 || l.InputBytes > dnsfilter.MaxRuleBytes || l.Rules <= 0 || l.Rules > dnsfilter.MaxRules || l.RuleBytes <= 0 || l.RuleBytes > dnsfilter.MaxRuleBytes {
		return nil, errors.New("invalid source or admission budget")
	}
	if _, err := hex.DecodeString(s.Digest); err != nil {
		return nil, errors.New("invalid source digest")
	}
	c := &Candidate{source: s, names: make(map[string]struct{})}
	limit := &io.LimitedReader{R: r, N: int64(l.InputBytes) + 1}
	h := sha256.New()
	scan := bufio.NewScanner(io.TeeReader(limit, h))
	scan.Buffer(make([]byte, 1024), 4096)
	line := 0
	for scan.Scan() {
		line++
		raw := strings.TrimSpace(scan.Text())
		if raw == "" {
			continue
		}
		if s.Format == "adblock-domain-anchor" {
			if strings.HasPrefix(raw, "!#") {
				return nil, fmt.Errorf("unsupported directive on line %d", line)
			}
			if (line == 1 && raw == "[Adblock Plus]") || strings.HasPrefix(raw, "!") {
				continue
			}
			if !strings.HasPrefix(raw, "||") || !strings.HasSuffix(raw, "^") {
				return nil, fmt.Errorf("unsupported rule on line %d", line)
			}
			raw = strings.TrimSuffix(strings.TrimPrefix(raw, "||"), "^")
		} else if strings.HasPrefix(raw, "#") {
			continue
		}
		n := dnsfilter.NormalizeName(raw)
		if !dnsfilter.ValidName(n) {
			return nil, fmt.Errorf("unsupported rule on line %d", line)
		}
		if _, ok := c.names[n]; ok {
			continue
		}
		bytes := len("block  \n") + len(c.kind()) + len(n)
		if len(c.names) >= l.Rules || bytes > l.RuleBytes-c.normalizedBytes {
			return nil, errors.New("candidate exceeds rule budget")
		}
		c.names[n] = struct{}{}
		c.normalizedBytes += bytes
	}
	if e := scan.Err(); e != nil {
		return nil, e
	}
	if limit.N <= 0 || len(c.names) == 0 || !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), s.Digest) {
		return nil, errors.New("incomplete, empty or unverified candidate")
	}
	return c, nil
}

// Uncovered counts supplement entries not already fully covered by the base.
// Exact rules never cover suffixes, even if the spelling is identical.
func Uncovered(extra, base *Candidate) int {
	n := 0
	for name := range extra.names {
		covered := false
		if base.kind() == "exact" {
			_, same := base.names[name]
			covered = same && extra.kind() == "exact"
		} else {
			for tail := name; ; {
				if _, ok := base.names[tail]; ok {
					covered = true
					break
				}
				_, next, ok := strings.Cut(tail, ".")
				if !ok {
					break
				}
				tail = next
			}
		}
		if !covered {
			n++
		}
	}
	return n
}

// BaseCandidate is a shortlist for assessment, never an installation decision.
func BaseCandidate(ramMiB int) string {
	switch {
	case ramMiB <= 0:
		return ""
	case ramMiB < 256:
		return "peter-lowe"
	case ramMiB < 512:
		return "hagezi-light"
	case ramMiB < 1024:
		return "hagezi-normal"
	default:
		return "hagezi-pro"
	}
}

// VendorSuggestion only accepts confirmed vendor/OS metadata or owner labels.
// An OUI, a hostname or a device's DNS traffic alone does not qualify.
func VendorSuggestion(vendor string, trusted, declined, fullyCovered bool) string {
	if !trusted || declined || fullyCovered {
		return ""
	}
	switch strings.ToLower(strings.TrimSpace(vendor)) {
	case "oppo", "realme":
		return "native.oppo-realme"
	case "xiaomi", "huawei", "samsung", "apple", "microsoft", "amazon", "roku", "vivo":
		return "native." + strings.ToLower(strings.TrimSpace(vendor))
	case "lg webos", "webos":
		return "native.webos"
	}
	return ""
}
