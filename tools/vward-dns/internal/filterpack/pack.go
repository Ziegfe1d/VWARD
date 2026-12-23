// Package filterpack compiles explicit, staged DNS subscriptions. Compact files
// contain sorted names once and a bit set per source for exact/suffix matches.
package filterpack

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/dnsfilter"
	"io"
	"sort"
	"strings"
	"time"
)

const magic = "VWFILT1\n"
const mib = 1 << 20

var errInvalid = errors.New("invalid or incomplete filter generation")

type Budget struct {
	RAMMiB              int
	Available, FreeDisk uint64
}
type limits struct {
	bytes, rows int
	reserve     uint64
}

func (b Budget) limits() (limits, error) {
	var v limits
	switch {
	case b.RAMMiB < 96:
		return v, errors.New("filter generation memory tier unavailable")
	case b.RAMMiB < 240:
		v = limits{3 * mib, 50000, 40 * mib}
	case b.RAMMiB < 480:
		v = limits{9 * mib, 220000, 64 * mib}
	case b.RAMMiB < 960:
		v = limits{19 * mib, 450000, 96 * mib}
	default:
		v = limits{40 * mib, 900000, 128 * mib}
	}
	return v, nil
}

// Estimated worst-case transient allowance (including reader/compiler working
// maps, key sorting, serialization and two resident generations). No swap used.
func (b Budget) admit(n int, writing bool) (limits, error) {
	l, e := b.limits()
	if e != nil {
		return l, e
	}
	if n <= 0 || n > l.bytes {
		return l, errors.New("filter bytes exceed tier")
	}
	raw := uint64(n)
	rows := min(uint64(l.rows), raw/3+1)
	need := 2*raw + rows*16 + 8*mib
	if writing {
		need = 6*raw + rows*128 + 16*mib
		if b.FreeDisk < 3*raw+8*mib {
			return l, errors.New("insufficient free storage for staging and rollback")
		}
	}
	if b.Available < l.reserve+need {
		return l, errors.New("insufficient available memory for filter generation")
	}
	return l, nil
}

type Spec struct {
	ID    string `json:"id"`
	SHA   string `json:"sha256"`
	Date  string `json:"snapshot_date"`
	Bytes int    `json:"bytes"`
}
type Feed struct {
	Spec
	Read io.Reader
}

var files = map[string]string{"hagezi-light": "light", "hagezi-normal": "multi", "hagezi-pro-mini": "pro.mini", "hagezi-pro": "pro", "hagezi-pro-plusplus": "pro.plus", "native.oppo-realme": "native.oppo-realme", "native.xiaomi": "native.xiaomi", "native.huawei": "native.huawei", "native.samsung": "native.samsung", "native.apple": "native.apple", "native.microsoft": "native.winoffice", "native.amazon": "native.amazon", "native.webos": "native.lgwebos", "native.roku": "native.roku", "native.vivo": "native.vivo"}

type Origin struct{ URL, License, Format string }

func Provenance(id string) (Origin, bool) {
	if id == "peter-lowe" {
		return Origin{"https://pgl.yoyo.org/adservers/serverlist.php?hostformat=nohtml&showintro=0&mimetype=plaintext", "https://pgl.yoyo.org/adservers/policy.php", "exact"}, true
	}
	if f, ok := files[id]; ok {
		return Origin{"https://cdn.jsdelivr.net/gh/hagezi/dns-blocklists@latest/adblock/" + f + ".txt", "https://github.com/hagezi/dns-blocklists/blob/main/LICENSE", "suffix"}, true
	}
	return Origin{}, false
}
func specsOK(v []Spec, l limits) (int, error) {
	if len(v) < 1 || len(v) > 16 {
		return 0, errInvalid
	}
	seen := map[string]bool{}
	base := 0
	total := 0
	for _, s := range v {
		_, ok := Provenance(s.ID)
		_, e := hex.DecodeString(s.SHA)
		_, date := time.Parse("2006-01-02", s.Date)
		if !ok || seen[s.ID] || len(s.SHA) != 64 || e != nil || s.SHA != strings.ToLower(s.SHA) || date != nil || s.Bytes <= 0 || s.Bytes > l.bytes-total {
			return 0, errInvalid
		}
		seen[s.ID] = true
		if !strings.HasPrefix(s.ID, "native.") {
			base++
		}
		total += s.Bytes
	}
	if base > 1 {
		return 0, errors.New("select one base source, not overlapping alternatives")
	}
	return total, nil
}

type mask struct{ exact, suffix uint16 }
type Packed struct {
	raw     []byte
	offsets []uint32
	specs   []Spec
}

func (p *Packed) Names() int    { return len(p.offsets) }
func (p *Packed) Specs() []Spec { return append([]Spec(nil), p.specs...) }
func (p *Packed) entry(i int) ([]byte, mask) {
	o := int(p.offsets[i])
	r := p.raw[o:]
	return r[5 : 5+int(r[4])], mask{binary.LittleEndian.Uint16(r), binary.LittleEndian.Uint16(r[2:])}
}
func (p *Packed) matching(name string) uint16 {
	if p == nil {
		return 0
	}
	q := dnsfilter.NormalizeName(name)
	var bits uint16
	for part := q; ; {
		v := []byte(part)
		i := sort.Search(p.Names(), func(i int) bool { x, _ := p.entry(i); return bytes.Compare(x, v) >= 0 })
		if i < p.Names() {
			x, m := p.entry(i)
			if bytes.Equal(x, v) {
				bits |= m.suffix
				if part == q {
					bits |= m.exact
				}
			}
		}
		_, next, ok := strings.Cut(part, ".")
		if !ok {
			break
		}
		part = next
	}
	return bits
}
func (p *Packed) Blocks(name string) bool { return p.matching(name) != 0 }
func (p *Packed) Sources(name string) []string {
	bits := p.matching(name)
	var ids []string
	for i, s := range p.specs {
		if bits&(1<<i) != 0 {
			ids = append(ids, s.ID)
		}
	}
	return ids
}
func Build(feeds []Feed, b Budget) ([]byte, error) {
	l, e := b.limits()
	if e != nil {
		return nil, e
	}
	if len(feeds) == 0 || len(feeds) > 16 {
		return nil, errInvalid
	}
	v := make([]Spec, len(feeds))
	for i, f := range feeds {
		v[i] = f.Spec
	}
	size, e := specsOK(v, l)
	if e != nil {
		return nil, e
	}
	if _, e = b.admit(size, true); e != nil {
		return nil, e
	}
	names := map[string]mask{}
	for j, f := range feeds {
		if f.Read == nil {
			return nil, errInvalid
		}
		o, _ := Provenance(f.ID)
		suffix := o.Format == "suffix"
		lim := &io.LimitedReader{R: f.Read, N: int64(f.Bytes) + 1}
		h := sha256.New()
		scan := bufio.NewScanner(io.TeeReader(lim, h))
		scan.Buffer(make([]byte, 1024), 4096)
		line, entries := 0, 0
		for scan.Scan() {
			line++
			s := strings.TrimSpace(scan.Text())
			if s == "" {
				continue
			}
			if suffix {
				if strings.HasPrefix(s, "!#") {
					return nil, errInvalid
				}
				if strings.HasPrefix(s, "!") || line == 1 && s == "[Adblock Plus]" {
					continue
				}
				if !strings.HasPrefix(s, "||") || !strings.HasSuffix(s, "^") {
					return nil, errInvalid
				}
				s = s[2 : len(s)-1]
			} else if strings.HasPrefix(s, "#") {
				continue
			}
			name := dnsfilter.NormalizeName(s)
			if !dnsfilter.ValidName(name) {
				return nil, errInvalid
			}
			m := names[name]
			if suffix {
				m.suffix |= 1 << j
			} else {
				m.exact |= 1 << j
			}
			names[name] = m
			entries++
			if len(names) > l.rows {
				return nil, errors.New("unique names exceed tier")
			}
		}
		if e = scan.Err(); e != nil {
			return nil, e
		}
		if entries == 0 || lim.N != 1 || fmt.Sprintf("%x", h.Sum(nil)) != f.SHA {
			return nil, errors.New("source checksum, size or content mismatch")
		}
	}
	keys := make([]string, 0, len(names))
	n := 0
	for k := range names {
		keys = append(keys, k)
		n += 5 + len(k)
	}
	sort.Strings(keys)
	meta, _ := json.Marshal(v)
	size = n + len(magic) + 8 + len(meta) + 32
	if size > l.bytes {
		return nil, errors.New("compiled generation exceeds tier")
	}
	raw := make([]byte, 0, size)
	raw = append(raw, magic...)
	raw = binary.LittleEndian.AppendUint32(raw, uint32(len(meta)))
	raw = binary.LittleEndian.AppendUint32(raw, uint32(len(keys)))
	raw = append(raw, meta...)
	for _, k := range keys {
		m := names[k]
		raw = binary.LittleEndian.AppendUint16(raw, m.exact)
		raw = binary.LittleEndian.AppendUint16(raw, m.suffix)
		raw = append(raw, byte(len(k)))
		raw = append(raw, k...)
	}
	h := sha256.Sum256(raw)
	return append(raw, h[:]...), nil
}
func Read(r io.Reader, size int, b Budget) (*Packed, error) {
	if _, e := b.admit(size, false); e != nil {
		return nil, e
	}
	raw := make([]byte, size)
	if _, e := io.ReadFull(r, raw); e != nil {
		return nil, e
	}
	var extra [1]byte
	if n, e := r.Read(extra[:]); n != 0 || e != io.EOF {
		return nil, errInvalid
	}
	return parse(raw, b)
}
func parse(raw []byte, b Budget) (*Packed, error) {
	l, e := b.admit(len(raw), false)
	if e != nil {
		return nil, e
	}
	if len(raw) < 48 || string(raw[:8]) != magic {
		return nil, errInvalid
	}
	end := len(raw) - 32
	h := sha256.Sum256(raw[:end])
	if !bytes.Equal(h[:], raw[end:]) {
		return nil, errInvalid
	}
	m64 := uint64(binary.LittleEndian.Uint32(raw[8:12]))
	n64 := uint64(binary.LittleEndian.Uint32(raw[12:16]))
	if m64 > 8192 || m64+16 > uint64(end) || n64 == 0 || n64 > uint64(l.rows) || n64*8 > uint64(end)-m64-16 {
		return nil, errInvalid
	}
	off := 16 + int(m64)
	var specs []Spec
	if json.Unmarshal(raw[16:off], &specs) != nil {
		return nil, errInvalid
	}
	canon, _ := json.Marshal(specs)
	if !bytes.Equal(canon, raw[16:off]) {
		return nil, errInvalid
	}
	if _, e := specsOK(specs, l); e != nil {
		return nil, e
	}
	var em, sm uint16
	for i, s := range specs {
		o, _ := Provenance(s.ID)
		if o.Format == "exact" {
			em |= 1 << i
		} else {
			sm |= 1 << i
		}
	}
	p := &Packed{raw: raw, offsets: make([]uint32, int(n64)), specs: specs}
	var previous []byte
	for i := range p.offsets {
		if off+5 > end {
			return nil, errInvalid
		}
		p.offsets[i] = uint32(off)
		sz := int(raw[off+4])
		if sz == 0 || off+5+sz > end {
			return nil, errInvalid
		}
		k, m := p.entry(i)
		if m.exact|m.suffix == 0 || m.exact&^em != 0 || m.suffix&^sm != 0 || !dnsfilter.ValidName(string(k)) || bytes.Compare(previous, k) >= 0 {
			return nil, errInvalid
		}
		previous = k
		off += 5 + sz
	}
	if off != end {
		return nil, errInvalid
	}
	return p, nil
}

type scoped struct {
	p    *Packed
	mask uint16
}

func (s scoped) Blocks(n string) bool { return s.p.matching(n)&s.mask != 0 }

// Shared excludes every vendor-only bit. A forwarded router peer is never
// sufficient to attach vendor-specific DNS rules to the whole household.
func (p *Packed) Shared() dnsfilter.External {
	var m uint16
	for i, s := range p.specs {
		if !strings.HasPrefix(s.ID, "native.") {
			m |= 1 << i
		}
	}
	return scoped{p, m}
}

// Vendor shares this exact immutable packed object and selects the base bits
// plus one explicitly chosen, present vendor source. No rule copies per peer.
func (p *Packed) Vendor(id string) (dnsfilter.External, bool) {
	if p == nil || !strings.HasPrefix(id, "native.") {
		return nil, false
	}
	var mask uint16
	found := false
	for i, s := range p.specs {
		if !strings.HasPrefix(s.ID, "native.") || s.ID == id {
			mask |= 1 << i
		}
		if s.ID == id {
			found = true
		}
	}
	if !found {
		return nil, false
	}
	return scoped{p, mask}, true
}
