package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/miekg/dns"
)

// Only exact native rows that this installation created and confirmed.
type adsOwnership struct {
	Schema      int
	Engine      bool
	Profiles    map[string][]string
	Assignments []string
}

func adsOwnershipPath() string { return filepath.Join(filepath.Dir(configPath()), "ads-owned.json") }
func adsKnownProfile(name string) bool {
	for _, p := range adsProfiles {
		if p.name == name {
			return true
		}
	}
	return false
}
func adsProfileRows(lines []string, name string) []string {
	var rows []string
	for _, l := range lines {
		a := strings.Fields(l)
		if len(a) >= 3 && a[0] == "filter" && a[1] == "profile" && a[2] == name {
			rows = append(rows, strings.Join(a, " "))
		}
	}
	sort.Strings(rows)
	return rows
}
func adsAssignmentSafe(l string) bool {
	a := strings.Fields(l)
	if len(a) != 6 || a[0] != "filter" || a[1] != "assign" || a[3] != "profile" || !adsKnownProfile(a[5]) {
		return false
	}
	if a[2] == "interface" {
		return safeGroup(a[4])
	}
	if a[2] == "host" {
		m, e := net.ParseMAC(a[4])
		return e == nil && len(m) == 6
	}
	return false
}
func readADSOwnership() (adsOwnership, error) {
	var own adsOwnership
	p := adsOwnershipPath()
	fi, e := os.Lstat(p)
	if os.IsNotExist(e) {
		return adsOwnership{Schema: 1, Profiles: map[string][]string{}}, nil
	}
	if e != nil || !fi.Mode().IsRegular() || fi.Size() > 32*1024 {
		return own, errors.New("неподтверждённое владение ADS")
	}
	f, e := os.Open(p)
	if e != nil {
		return own, e
	}
	defer f.Close()
	dec := json.NewDecoder(io.LimitReader(f, 32*1024+1))
	dec.DisallowUnknownFields()
	if e = dec.Decode(&own); e != nil {
		return own, e
	}
	if dec.Decode(new(any)) != io.EOF || own.Schema != 1 || len(own.Profiles) > adsNativeProfileLimit || len(own.Assignments) > 256 {
		return own, errors.New("неверный журнал владения ADS")
	}
	if own.Profiles == nil {
		own.Profiles = map[string][]string{}
	}
	for n, rows := range own.Profiles {
		if !adsKnownProfile(n) || len(rows) == 0 || len(rows) > 8 || !slices.Equal(rows, adsProfileRows(rows, n)) {
			return own, errors.New("неверные данные профиля ADS")
		}
	}
	seen := map[string]bool{}
	for _, a := range own.Assignments {
		if !adsAssignmentSafe(a) || seen[a] {
			return own, errors.New("неверное назначение ADS")
		}
		seen[a] = true
	}
	return own, nil
}
func writeADSOwnership(own adsOwnership) error {
	p := adsOwnershipPath()
	if fi, e := os.Lstat(p); e == nil && !fi.Mode().IsRegular() {
		return errors.New("неподтверждённый файл владения ADS")
	} else if e != nil && !os.IsNotExist(e) {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(p), ".ads-owned-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	e = json.NewEncoder(f).Encode(own)
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e == nil {
		e = ce
	}
	if e != nil {
		return e
	}
	if e = os.Rename(f.Name(), p); e != nil {
		return e
	}
	return syncPendingDir(p)
}
func adsRemovalPlan(lines []string, lan string, own adsOwnership) ([]string, error) {
	st := adsReadState(lines)
	active := map[string]bool{}
	other := false
	for name, profile := range st.profiles {
		if adsKnownProfile(name) {
			var p adsProfile
			for _, x := range adsProfiles {
				if x.name == name {
					p = x
				}
			}
			expected, ok := own.Profiles[name]
			if !ok || !slices.Equal(expected, adsProfileRows(lines, name)) || !adsProfileMatches(st, p, lan) {
				return nil, errors.New("владение DNS-профилем не подтверждено; настройки сохранены")
			}
			active[name] = true
			continue
		}
		other = true
		for _, u := range profile.upstreams {
			for _, p := range adsProfiles {
				if u == fmt.Sprintf("dns53 %s:%d", lan, p.port) {
					return nil, errors.New("сторонний DNS-профиль использует ADS")
				}
			}
		}
	}
	for _, l := range lines {
		a := strings.Fields(l)
		if len(a) > 1 && a[0] == "filter" && a[1] != "profile" && a[1] != "assign" && a[1] != "engine" {
			other = true
		}
	}
	var cmds []string
	for _, a := range st.assignments {
		row := strings.Join(a, " ")
		if active[a[5]] {
			if !adsAssignmentSafe(row) || !slices.Contains(own.Assignments, row) {
				return nil, errors.New("стороннее назначение ADS; настройки сохранены")
			}
			cmds = append(cmds, "dns-proxy no filter assign "+a[2]+" profile "+a[4])
		} else if adsKnownProfile(a[5]) {
			return nil, errors.New("неподтверждённая зависимость ADS")
		} else {
			other = true
		}
	}
	for _, p := range adsProfiles {
		if active[p.name] {
			cmds = append(cmds, "dns-proxy no filter profile "+p.name)
		}
	}
	if own.Engine && !other && st.engine == "public" {
		cmds = append(cmds, "dns-proxy no filter engine")
	}
	return cmds, nil
}

// Reuse the same native writer lock and durable pending receipt as the
// domain/IP writers. In-flight native saves cannot persist unknown ADS deltas.
func beginADSNative(c configuration, duringInstall bool) (*os.File, error) {
	l, e := lockNativeLists(c.Runtime)
	if e != nil {
		return nil, e
	}
	if e = catalogMutationGuardMode(c, duringInstall); e != nil {
		l.Close()
		return nil, e
	}
	return l, nil
}
func adsNativeCall(c configuration, t *nativeListTxn, cmd string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	_, e := t.call(ctx, cmd, func(ctx context.Context, cmd string) (string, error) {
		out, e := nativeCommand(ctx, c.NDMC, cmd)
		if e == nil && cmd == "copy running-config startup-config" {
			acknowledged := false
			for _, l := range strings.Split(out, "\n") {
				if strings.TrimRight(l, "\r") == "Copied: running-config -> startup-config" {
					acknowledged = true
				}
			}
			if !acknowledged {
				return "", errors.New("синхронное сохранение Keenetic не подтверждено")
			}
		}
		if e == nil && strings.Contains(strings.ToLower(out), "not found") {
			return "", errors.New("недопустимая команда ndmc")
		}
		return out, e
	})
	return e
}
func adsOrdinaryDNS(c configuration) error {
	m := new(dns.Msg)
	m.SetQuestion("yandex.ru.", dns.TypeA)
	r, _, e := (&dns.Client{Timeout: 5 * time.Second}).Exchange(m, net.JoinHostPort(c.RouterDNS, "53"))
	if e != nil || r == nil || r.Rcode != dns.RcodeSuccess || len(r.Answer) == 0 {
		return errors.New("обычный DNS не подтверждён; ADS оставлен запущенным")
	}
	return nil
}

// A global native save includes other users' edits. For an install/removal,
// compare saved state before the first write or require explicit consent.
func adsSavedBoundary(c configuration) error {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	norm := func(s string) string {
		return strings.TrimSuffix(strings.TrimRight(strings.ReplaceAll(s, "\r\n", "\n"), "\n"), "\n\x1b[K")
	}
	raw, e := nativeCommand(ctx, c.NDMC, "show running-config")
	if e != nil {
		return e
	}
	raw = norm(raw)
	if _, e = adsConfigLines(raw); e != nil {
		return e
	}
	running, re := nativeCommand(ctx, c.NDMC, "more running-config")
	saved, se := nativeCommand(ctx, c.NDMC, "more startup-config")
	if re == nil && se == nil && raw != "" && raw == norm(running) && raw == norm(saved) {
		return nil
	}
	if os.Getenv("VWARD_ALLOW_SAVE_CURRENT") == "1" {
		return nil
	}
	return errors.New("текущие настройки Keenetic не подтверждены как сохранённые; сохраните их вручную либо подтвердите VWARD_ALLOW_SAVE_CURRENT=1")
}
