package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/domaininventory"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/rci"
)

var errImportFrame = errors.New("native import state not independently verified")

type nativeImportRouter struct {
	group                 string
	read                  func(bool) (string, error)
	send                  func([]string) ([]rci.Result, error)
	baseline, other, last string
}

// Only the exact existing target's include/exclude rows may differ. Even an
// unrelated unsaved change must not be persisted by a global configuration save.
func importOther(raw, g string) string {
	var b strings.Builder
	target := false
	for _, l := range strings.Split(raw, "\n") {
		f := strings.Fields(l)
		if l != "" && l[0] != ' ' && l[0] != '\t' {
			target = len(f) == 3 && f[0] == "object-group" && f[1] == "fqdn" && f[2] == g
		}
		if target && len(f) == 2 && (f[0] == "include" || f[0] == "exclude") && (l[0] == ' ' || l[0] == '\t') {
			continue
		}
		b.WriteString(l)
		b.WriteByte('\n')
	}
	return b.String()
}
func (r *nativeImportRouter) epoch() string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(r.baseline)))
}
func (r *nativeImportRouter) frame(saved bool) (string, error) {
	raw, e := r.read(saved)
	if e != nil {
		return "", errImportFrame
	}
	x, e := domaininventory.CanonicalImportFrame(raw, r.group)
	if e != nil {
		return "", errImportFrame
	}
	return x, nil
}
func (r *nativeImportRouter) sample() (string, string, error) {
	a, e := r.frame(false)
	if e != nil {
		return "", "", e
	}
	b, e := r.frame(true)
	if e != nil {
		return "", "", e
	}
	c, e := r.frame(false)
	if e != nil || a != c {
		return "", "", errImportFrame
	}
	return a, b, nil
}
func (r *nativeImportRouter) Read(_ []string) (*ndm.Model, error) {
	live, flash, e := r.sample()
	if e != nil {
		return nil, e
	}
	if r.baseline == "" {
		if flash != live {
			return nil, errImportFrame
		}
		r.baseline = flash
		r.other = importOther(live, r.group)
	}
	if flash != r.baseline || importOther(live, r.group) != r.other {
		return nil, errImportFrame
	}
	r.last = live
	m := ndm.ParseRunning(live)
	if !importTarget(m, r.group) {
		return nil, errImportFrame
	}
	return m, nil
}
func (r *nativeImportRouter) Send(c []string) ([]rci.Result, error) {
	// Revalidate the exact state that the executor just admitted, including disk.
	before := r.last
	if before == "" {
		return nil, errImportFrame
	}
	m, e := r.Read(nil)
	if e != nil || r.last != before {
		return nil, errImportFrame
	}
	if len(c) == 1 && c[0] == "system configuration save" {
		res, e := r.send(c)
		if e != nil || len(res) != 1 || res[0].Status != "message" {
			return nil, errImportFrame
		}
		live, flash, e := r.sample()
		if e != nil || live != before || flash != live {
			return nil, errImportFrame
		}
		r.baseline = flash
		return res, nil
	}
	if len(c) == 0 || len(c) > 300 {
		return nil, errImportFrame
	}
	// Whitelist the precise inverse as well as additions; reject scope widening.
	for _, cmd := range c {
		parts := strings.Fields(strings.TrimPrefix(cmd, "no "))
		if len(parts) != 5 || parts[0] != "object-group" || parts[1] != "fqdn" || parts[2] != r.group || (parts[3] != "include" && parts[3] != "exclude") || !importDomains(importMembers{Include: []string{parts[4]}, Exclude: []string{}}) {
			return nil, errImportFrame
		}
		if e := m.Apply(cmd); e != nil {
			return nil, errImportFrame
		}
	}
	return r.send(c)
}
