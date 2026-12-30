package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const serverPageSize = 100

func validServerCountry(s string) bool {
	return len(s) == 2 && s[0] >= 'A' && s[0] <= 'Z' && s[1] >= 'A' && s[1] <= 'Z'
}
func validServerPreference(s string) bool {
	if s == "" {
		return true
	}
	if len(s) != sha256.Size*2 {
		return false
	}
	_, e := hex.DecodeString(s)
	return e == nil && s == strings.ToLower(s)
}

// Identity is private config metadata, never a public selection token. Label
// and order are excluded: exact transport parameters must survive refresh.
func serverFingerprint(n node) string {
	b, _ := json.Marshal([]string{n.Country, strings.ToLower(n.Host), strconv.Itoa(n.Port), n.ID, n.Q.Encode()})
	return fmt.Sprintf("%x", sha256.Sum256(b))
}
func uniqueServers(nodes []node) []node {
	out := make([]node, 0, len(nodes))
	seen := make(map[string]bool, len(nodes))
	for _, n := range nodes {
		if !validServerCountry(n.Country) {
			continue
		}
		// Incomplete identity cannot prove duplication. Parsed production
		// profiles have both fields, but keep unknown identity distinct.
		if n.Host == "" || n.ID == "" {
			out = append(out, n)
			continue
		}
		id := serverFingerprint(n)
		if !seen[id] {
			seen[id] = true
			out = append(out, n)
		}
	}
	return out
}

// A subscription label is untrusted text, not an endpoint. Only printable
// human-label characters are displayed, and known secret/endpoint values are
// never copied from the raw profile. Number selection still works without a label.
func safeServerLabel(n node) string {
	const hidden = "Без имени"
	s := strings.TrimSpace(n.Name)
	if s == "" || len(s) > 200 || !utf8.ValidString(s) || s == hidden {
		return hidden
	}
	low := strings.ToLower(s)
	for _, v := range []string{n.Host, n.ID} {
		if v != "" && strings.Contains(low, strings.ToLower(v)) {
			return hidden
		}
	}
	for _, vs := range n.Q {
		for _, v := range vs {
			if len(v) >= 8 && strings.Contains(s, v) {
				return hidden
			}
		}
	}
	run := 0
	for _, r := range n.Name {
		// Dot/colon/slash/@/quotes and control characters are intentionally
		// excluded, avoiding accidental disclosure of IPs, URL or encoded keys.
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' {
			run++
			if run >= 28 {
				return hidden
			}
		} else {
			run = 0
		}
		if !(unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) || r == ' ' || r == '-' || r == '_' || r == '(' || r == ')' || r == '+' || r == '!' || r == '&' || r == '[' || r == ']' || (r >= 0x1f1e6 && r <= 0x1f1ff)) {
			return hidden
		}
	}
	return s
}

type serverCatalog struct {
	entries  []node
	revision string
}

func newServerCatalog(nodes []node) serverCatalog {
	var token [8]byte
	rev := ""
	if _, e := rand.Read(token[:]); e == nil {
		rev = hex.EncodeToString(token[:])
	}
	return serverCatalog{uniqueServers(nodes), rev}
}

type serverRow struct {
	Selector, Country, Name string
	Active                  bool
}
type serverPage struct {
	Rows               []serverRow
	Total, Page, Pages int
}

func (c serverCatalog) list(country string, page int, active node) (serverPage, error) {
	country = strings.ToUpper(country)
	if country != "" && !validServerCountry(country) {
		return serverPage{}, errors.New("неверный код страны")
	}
	if c.revision == "" {
		return serverPage{}, errors.New("не удалось сформировать список серверов")
	}
	if page < 1 || page > (len(c.entries)+serverPageSize-1)/serverPageSize+1 {
		return serverPage{}, errors.New("страница не найдена")
	}
	p := serverPage{Page: page}
	activeID := ""
	if active.Country != "" {
		activeID = serverFingerprint(active)
	}
	start := (page - 1) * serverPageSize
	for i, n := range c.entries {
		if country != "" && country != n.Country {
			continue
		}
		k := p.Total
		p.Total++
		if k >= start && k < start+serverPageSize {
			p.Rows = append(p.Rows, serverRow{fmt.Sprintf("%d@%s", i+1, c.revision), n.Country, safeServerLabel(n), activeID == serverFingerprint(n)})
		}
	}
	p.Pages = (p.Total + serverPageSize - 1) / serverPageSize
	if len(p.Rows) == 0 {
		return serverPage{}, errors.New("серверы на этой странице не найдены")
	}
	return p, nil
}
func (c serverCatalog) selectServer(args []string) (node, error) {
	if len(args) == 1 && strings.Contains(args[0], "@") {
		num, rev, ok := strings.Cut(args[0], "@")
		i, e := strconv.Atoi(num)
		if !ok || e != nil || i <= 0 || i > len(c.entries) || rev != c.revision || c.revision == "" {
			return node{}, errors.New("номер устарел или неверен; повторите vward servers")
		}
		return c.entries[i-1], nil
	}
	country, name := "", ""
	switch len(args) {
	case 1:
		name = args[0]
		if _, e := strconv.Atoi(name); e == nil {
			return node{}, errors.New("скопируйте полный номер из vward servers")
		}
	case 2:
		country = strings.ToUpper(args[0])
		name = args[1]
		if !validServerCountry(country) {
			return node{}, errors.New("неверный код страны")
		}
	default:
		return node{}, errors.New("vward server НОМЕР@РЕВИЗИЯ | [СТРАНА] ИМЯ")
	}
	name = strings.TrimSpace(name)
	if name == "" || name == "Без имени" {
		return node{}, errors.New("выберите сервер по номеру")
	}
	var found node
	count := 0
	for _, n := range c.entries {
		if (country == "" || country == n.Country) && safeServerLabel(n) == name {
			found = n
			count++
		}
	}
	if count != 1 {
		if count > 1 {
			return node{}, errors.New("имя неоднозначно; выберите сервер по номеру")
		}
		return node{}, errors.New("сервер не найден")
	}
	return found, nil
}
func parseServerListArgs(args []string) (string, int, error) {
	country := ""
	page := 1
	var e error
	if len(args) > 2 {
		return "", 0, errors.New("vward servers [СТРАНА] [СТРАНИЦА]")
	}
	if len(args) > 0 {
		country = args[0]
		if p, err := strconv.Atoi(country); err == nil && len(args) == 1 {
			page = p
			country = ""
		}
	}
	if len(args) == 2 {
		page, e = strconv.Atoi(args[1])
		if e != nil {
			return "", 0, errors.New("неверный номер страницы")
		}
	}
	return country, page, nil
}
func serverListReply(p serverPage) string { b, _ := json.Marshal(p); return "SERVERS " + string(b) }
func serverCLIResult(s string) (string, error) {
	if body, ok := strings.CutPrefix(s, "SERVER-ERROR "); ok {
		return "", errors.New(body)
	}
	body, ok := strings.CutPrefix(s, "SERVERS ")
	if !ok {
		return s, nil
	}
	var p serverPage
	if e := json.Unmarshal([]byte(body), &p); e != nil {
		return "", errors.New("не удалось прочитать список серверов")
	}
	var out strings.Builder
	fmt.Fprintf(&out, "Серверы (%d, стр. %d/%d):\n", p.Total, p.Page, p.Pages)
	for _, r := range p.Rows {
		mark := ""
		if r.Active {
			mark = " [активный]"
		}
		fmt.Fprintf(&out, "%s  %s  %s%s\n", r.Selector, r.Country, r.Name, mark)
	}
	fmt.Fprint(&out, "Выбор: vward server НОМЕР@РЕВИЗИЯ (скопируйте полный номер)")
	return out.String(), nil
}
