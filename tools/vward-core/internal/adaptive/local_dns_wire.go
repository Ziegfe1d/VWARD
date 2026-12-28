package adaptive

// This narrow maintenance-only DNS client never consults hosts, search
// domains, system resolvers or external fallbacks. UDP truncation, ambiguous
// answer ownership and every incomplete response are HOLD, not a route proof.
import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
	"strings"
)

var errLocalDNS = errors.New("local DNS response unverified")

func localDNSLookup(ctx context.Context, target, host string) ([]net.IP, error) {
	host = normalizeName(host)
	if host == "" {
		return nil, errLocalDNS
	}
	var out []net.IP
	for _, qt := range []uint16{1, 28} {
		q, err := localDNSQuestion(host, qt)
		if err != nil {
			return nil, err
		}
		var d net.Dialer
		c, err := d.DialContext(ctx, "udp4", target)
		if err != nil {
			return nil, err
		}
		deadline, ok := ctx.Deadline()
		if !ok {
			c.Close()
			return nil, errLocalDNS
		}
		if err = c.SetDeadline(deadline); err != nil {
			c.Close()
			return nil, err
		}
		if n, err := c.Write(q); err != nil || n != len(q) {
			c.Close()
			return nil, errLocalDNS
		}
		buf := make([]byte, 4097)
		n, err := c.Read(buf)
		c.Close()
		if err != nil {
			return nil, err
		}
		if n > 4096 {
			return nil, errLocalDNS
		}
		ips, err := localDNSResponse(buf[:n], q, host, qt)
		if err != nil {
			return nil, err
		}
		if qt == 1 && len(ips) == 0 {
			return nil, errLocalDNS
		}
		out = append(out, ips...)
	}
	return out, nil
}

func localDNSQuestion(host string, qt uint16) ([]byte, error) {
	q := make([]byte, 12)
	if _, err := rand.Read(q[:2]); err != nil {
		return nil, err
	}
	q[2] = 1 // standard query, RD
	q[5] = 1
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 {
			return nil, errLocalDNS
		}
		q = append(q, byte(len(label)))
		q = append(q, label...)
	}
	q = append(q, 0, byte(qt>>8), byte(qt), 0, 1)
	if len(q) > 271 {
		return nil, errLocalDNS
	}
	return q, nil
}

// DNS name compression permits only earlier offsets. Limit indirections,
// expanded length and labels, and return the actual next on-wire offset.
func localDNSName(b []byte, p int) (string, int, error) {
	var labels []string
	n := 0
	next := -1
	for hops := 0; hops < 128; hops++ {
		if p >= len(b) || p < 0 {
			return "", 0, errLocalDNS
		}
		l := int(b[p])
		if l&0xc0 == 0xc0 {
			if p+1 >= len(b) {
				return "", 0, errLocalDNS
			}
			ptr := ((l & 0x3f) << 8) | int(b[p+1])
			if ptr < 12 || ptr >= p {
				return "", 0, errLocalDNS
			}
			if next < 0 {
				next = p + 2
			}
			p = ptr
			continue
		}
		p++
		if l == 0 {
			if next < 0 {
				next = p
			}
			return strings.ToLower(strings.Join(labels, ".")), next, nil
		}
		if l > 63 || p+l > len(b) || n+l+1 > 254 {
			return "", 0, errLocalDNS
		}
		label := string(b[p : p+l])
		// DNS labels used by this routing program are ordinary ASCII host labels.
		// Refuse ambiguous escaped octets and separators in a wire label.
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
				return "", 0, errLocalDNS
			}
		}
		labels = append(labels, label)
		n += l + 1
		p += l
	}
	return "", 0, errLocalDNS
}
func localDNSResponse(b, q []byte, host string, qt uint16) ([]net.IP, error) {
	if len(b) < 12 || len(q) < 12 || b[0] != q[0] || b[1] != q[1] ||
		b[2]&0xf8 != 0x80 || b[2]&2 != 0 || b[3]&0x4f != 0 ||
		binary.BigEndian.Uint16(b[4:6]) != 1 {
		return nil, errLocalDNS
	}
	counts := []int{int(binary.BigEndian.Uint16(b[6:8])), int(binary.BigEndian.Uint16(b[8:10])), int(binary.BigEndian.Uint16(b[10:12]))}
	if counts[0]+counts[1]+counts[2] > 128 {
		return nil, errLocalDNS
	}
	name, pos, err := localDNSName(b, 12)
	if err != nil || name != host || pos+4 > len(b) || binary.BigEndian.Uint16(b[pos:]) != qt || binary.BigEndian.Uint16(b[pos+2:]) != 1 {
		return nil, errLocalDNS
	}
	pos += 4
	addresses := map[string][]net.IP{}
	aliases := map[string]string{}
	for section, count := range counts {
		for i := 0; i < count; i++ {
			owner, next, err := localDNSName(b, pos)
			if err != nil || next+10 > len(b) {
				return nil, errLocalDNS
			}
			typ := binary.BigEndian.Uint16(b[next:])
			class := binary.BigEndian.Uint16(b[next+2:])
			size := int(binary.BigEndian.Uint16(b[next+8:]))
			pos = next + 10
			end := pos + size
			if end > len(b) {
				return nil, errLocalDNS
			}
			if typ == 41 {
				return nil, errLocalDNS
			} // no EDNS request; extended status is unverified
			if section == 0 {
				if (typ == 1 || typ == 28 || typ == 5) && class != 1 {
					return nil, errLocalDNS
				}
				switch typ {
				case 1, 28:
					if owner == "" || typ != qt || (typ == 1 && size != 4) || (typ == 28 && size != 16) {
						return nil, errLocalDNS
					}
					addresses[owner] = append(addresses[owner], append(net.IP(nil), b[pos:end]...))
				case 5:
					if owner == "" {
						return nil, errLocalDNS
					}
					dest, n, err := localDNSName(b, pos)
					if err != nil || n != end || dest == "" {
						return nil, errLocalDNS
					}
					if prior, ok := aliases[owner]; ok && prior != dest {
						return nil, errLocalDNS
					}
					aliases[owner] = dest
				}
			}
			pos = end
		}
	}
	if pos != len(b) {
		return nil, errLocalDNS
	}
	seen := map[string]bool{}
	end := host
	for i := 0; i < 16; i++ {
		if seen[end] {
			return nil, errLocalDNS
		}
		seen[end] = true
		dest, ok := aliases[end]
		if !ok {
			break
		}
		if len(addresses[end]) != 0 {
			return nil, errLocalDNS
		}
		end = dest
	}
	if !seen[end] {
		return nil, errLocalDNS
	}
	for k := range aliases {
		if !seen[k] {
			return nil, errLocalDNS
		}
	}
	for k := range addresses {
		if k != end {
			return nil, errLocalDNS
		}
	}
	// A successful NOERROR/NODATA for the other family is allowed, but
	// a dangling CNAME is incomplete and must not authorize direct evidence.
	if len(aliases) > 0 && len(addresses[end]) == 0 {
		return nil, errLocalDNS
	}
	return addresses[end], nil
}
