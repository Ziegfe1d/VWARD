package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type vpnOwnership struct {
	Schema              int
	Google, Cloudflare  bool // legacy v1 receipt only; shared DoH is retained in v2.
	Hash                string
	AutoHash, RouteHash string
	AutoMembers         map[string]autoObservation // confirmed clean automatic additions (never inferred).
}

const googleDoH = "https://dns.google/dns-query"
const cloudflareDoH = "https://cloudflare-dns.com/dns-query"

func vpnOwnershipPath() string { return filepath.Join(filepath.Dir(configPath()), "vpn-prepare-owned") }
func readVPNOwnership() (vpnOwnership, error) {
	var o vpnOwnership
	p := vpnOwnershipPath()
	fi, e := os.Lstat(p)
	if e != nil {
		return o, e
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm()&0077 != 0 || fi.Size() > 256 {
		return o, errors.New("неподтверждённое владение VPN")
	}
	b, e := os.ReadFile(p)
	if e != nil {
		return o, e
	}
	f := strings.Fields(string(b))
	if len(f) == 4 && f[0] == "VWARD_VPN_OWNED_2" && hexDigest(f[1]) && hexDigest(f[2]) && hexDigest(f[3]) {
		return vpnOwnership{Schema: 2, Hash: f[1], AutoHash: f[2], RouteHash: f[3]}, nil
	}
	if len(f) != 4 || f[0] != "VWARD_VPN_OWNED_1" || (f[1] != "0" && f[1] != "1") || (f[2] != "0" && f[2] != "1") {
		return o, errors.New("неверный журнал владения VPN")
	}
	h, e := hex.DecodeString(f[3])
	if e != nil || len(h) != 32 {
		return o, errors.New("неверный отпечаток VPN")
	}
	o.Schema = 1
	o.Google = f[1] == "1"
	o.Cloudflare = f[2] == "1"
	o.Hash = f[3]
	return o, nil
}
func normalizeRetirementRaw(raw string) (string, error) {
	raw = strings.TrimSuffix(strings.TrimRight(strings.ReplaceAll(raw, "\r\n", "\n"), "\n"), "\n\x1b[K")
	if strings.ContainsAny(raw, "\r\x00\x1b") {
		return "", errors.New("неподтверждённый running-config")
	}
	var lines []string
	header := true
	seenStamp, seenDigest := false, false
	for _, l := range strings.Split(raw, "\n") {
		if !strings.HasPrefix(l, "! $$$ ") {
			header = false
		}
		if header {
			if stamp, ok := strings.CutPrefix(l, "! $$$ Last change: "); ok && !seenStamp {
				seenStamp = true
				if _, err := time.Parse(time.RFC1123, stamp); err == nil && strings.HasSuffix(stamp, " GMT") {
					continue
				}
			}
			if digest, ok := strings.CutPrefix(l, "! $$$ Md5 checksum: "); ok && !seenDigest {
				seenDigest = true
				if _, err := hex.DecodeString(digest); err == nil && len(digest) == 32 {
					continue
				}
			}
		}
		lines = append(lines, l)
	}
	return strings.Join(lines, "\n") + "\n", nil
}

// Native Keenetic metadata is not a configuration stanza. Retain the stable
// metadata in exact projections; remove it only for dependency/stanza parsing.
// A partial, unknown, or non-header sequence remains subject to strict checks.
func retirementConfigBody(raw string) string {
	lines := strings.Split(raw, "\n")
	fields := []string{"! $$$ Agent: ", "! $$$ Model: ", "! $$$ Username: ", "! $$$ Version: "}
	if len(lines) <= len(fields) {
		return raw
	}
	for i, prefix := range fields {
		value, ok := strings.CutPrefix(lines[i], prefix)
		if !ok || strings.TrimSpace(value) == "" || strings.ContainsAny(value, "\t\r\x00\x1b") {
			return raw
		}
	}
	return strings.Join(lines[len(fields):], "\n")
}

// Remove only exact proven owned stanza/rows in a dry projection. Its
// selected-line canonicalization is identical to router-prepare's awk.
func vpnOwnedProjection(raw string, o vpnOwnership) (string, string, error) {
	raw, e := normalizeRetirementRaw(raw)
	if e != nil {
		return "", "", e
	}
	if _, e = adsConfigLines(raw); e != nil {
		return "", "", e
	}
	if _, e = parseNativeLists(raw); e != nil {
		return "", "", e
	}
	var selected, out []string
	scope := ""
	seen := map[string]int{}
	selectLine := func(s, line string) { selected = append(selected, s+"|"+line) }
	for _, line := range strings.Split(strings.TrimSuffix(raw, "\n"), "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			if scope != "tun" && scope != "ru" && scope != "auto" {
				out = append(out, line)
			}
			continue
		}
		canon := strings.Join(f, " ")
		top := line[0] != ' ' && line[0] != '\t'
		if top && canon == "!" {
			if scope == "tun" || scope == "ru" || scope == "auto" {
				selectLine(scope, canon)
			} else {
				out = append(out, line)
			}
			scope = ""
			continue
		}
		if top {
			scope = ""
			switch canon {
			case "interface OpkgTun0":
				scope = "tun"
			case "object-group fqdn RU_Segment":
				scope = "ru"
			case "object-group fqdn Auto_Domains":
				scope = "auto"
			case "dns-proxy":
				scope = "dns"
			}
			if scope == "tun" || scope == "ru" || scope == "auto" {
				seen[scope]++
			}
		}
		if scope == "tun" || scope == "ru" || scope == "auto" {
			selectLine(scope, canon)
			continue
		}
		if scope == "dns" && !top {
			key := ""
			switch canon {
			case "route object-group RU_Segment ISP auto":
				key = "route-ru"
			case "route object-group Auto_Domains OpkgTun0 auto":
				key = "route-auto"
			case "https upstream " + googleDoH, "https upstream " + googleDoH + " dnsm":
				if o.Google {
					key = "doh-google"
				}
			case "https upstream " + cloudflareDoH, "https upstream " + cloudflareDoH + " dnsm":
				if o.Cloudflare {
					key = "doh-cloudflare"
				}
			}
			if key != "" {
				seen[key]++
				selectLine("dns", canon)
				continue
			}
		}
		out = append(out, line)
	}
	for _, k := range []string{"tun", "ru", "auto", "route-ru", "route-auto"} {
		if seen[k] != 1 {
			return "", "", errors.New("штатные VPN-объекты изменились")
		}
	}
	if o.Google && seen["doh-google"] != 1 || o.Cloudflare && seen["doh-cloudflare"] != 1 {
		return "", "", errors.New("штатный DoH изменился")
	}
	return strings.Join(selected, "\n") + "\n", strings.Join(out, "\n") + "\n", nil
}

// A clean daemon shutdown and matching manual epoch may establish individual
// automatic entries, never ownership of unknown/manual includes or excludes.
func retirementAutoMembers(path string, now time.Time) map[string]autoObservation {
	st, e := os.Lstat(path)
	if e != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Size() > autoSeenMaxBytes {
		return nil
	}
	epoch, ok := readManualEpoch(path)
	if !ok {
		return nil
	}
	raw, e := os.ReadFile(path)
	if e != nil {
		return nil
	}
	var s autoSeenState
	if json.Unmarshal(raw, &s) != nil || s.Schema != 2 || !s.Clean || s.Epoch != epoch || s.Saved <= 0 || now.Unix() < s.Saved || now.Unix()-s.Saved > int64(48*time.Hour/time.Second) || len(s.Entries) > autoMaxSeen {
		return nil
	}
	for d, v := range s.Entries {
		if !autoHost(d) || !safeGroup(v.Group) || v.Seen <= 0 || v.Seen > s.Saved {
			return nil
		}
	}
	return s.Entries
}

const vpnAutoRoute = "route object-group Auto_Domains OpkgTun0 auto"

func vpnDigest(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

// Split complete native stanzas, preserving their original bytes for retained
// objects. The shell installer canonicalizes the same owned lines.
type vpnV2Parts struct {
	Lines                        []string
	Tun, Auto                    []int
	Route                        int
	TunHash, AutoHash, RouteHash string
	AutoDomains                  []string
	AutoOther                    bool
}

func vpnV2Inventory(raw string) (vpnV2Parts, error) {
	p := vpnV2Parts{Route: -1}
	raw, e := normalizeRetirementRaw(raw)
	if e != nil {
		return p, e
	}
	if _, e = adsConfigLines(raw); e != nil {
		return p, e
	}
	if _, e = parseNativeLists(raw); e != nil {
		return p, e
	}
	p.Lines = strings.Split(strings.TrimSuffix(raw, "\n"), "\n")
	scope := ""
	tunN, autoN := 0, 0
	var tc, ac []string
	for i, line := range p.Lines {
		f := strings.Fields(line)
		if len(f) == 0 {
			if scope == "tun" {
				p.Tun = append(p.Tun, i)
			} else if scope == "auto" {
				p.Auto = append(p.Auto, i)
			}
			continue
		}
		canon := strings.Join(f, " ")
		top := line[0] != ' ' && line[0] != '\t'
		if top && canon == "!" {
			if scope == "tun" {
				p.Tun = append(p.Tun, i)
				tc = append(tc, canon)
			}
			if scope == "auto" {
				p.Auto = append(p.Auto, i)
				ac = append(ac, canon)
			}
			scope = ""
			continue
		}
		if top {
			scope = ""
			switch canon {
			case "interface OpkgTun0":
				scope = "tun"
				tunN++
			case "object-group fqdn Auto_Domains":
				scope = "auto"
				autoN++
			case "dns-proxy":
				scope = "dns"
			}
		}
		if scope == "tun" {
			p.Tun = append(p.Tun, i)
			tc = append(tc, canon)
			continue
		}
		if scope == "auto" {
			p.Auto = append(p.Auto, i)
			if !top && len(f) == 2 && f[0] == "include" {
				if !autoHost(f[1]) {
					p.AutoOther = true
				}
				p.AutoDomains = append(p.AutoDomains, f[1])
				continue
			}
			if !top && f[0] != "description" {
				p.AutoOther = true
			}
			ac = append(ac, canon)
			continue
		}
		if scope == "dns" && !top && canon == vpnAutoRoute {
			if p.Route >= 0 {
				return p, errors.New("повтор маршрута Auto")
			}
			p.Route = i
			p.RouteHash = vpnDigest(canon + "\n")
		}
	}
	if tunN != 1 || autoN > 1 || len(tc) < 2 || tc[len(tc)-1] != "!" || autoN == 1 && (len(ac) < 2 || ac[len(ac)-1] != "!") {
		return p, errors.New("штатный туннель/список не подтверждён")
	}
	p.TunHash = vpnDigest(strings.Join(tc, "\n") + "\n")
	if autoN == 1 {
		p.AutoHash = vpnDigest(strings.Join(ac, "\n") + "\n")
	}
	return p, nil
}
func vpnRemovalPlan(raw string, o vpnOwnership) ([]string, string, error) {
	if o.Schema != 2 {
		return nil, "", errors.New("раздельное владение VPN и списком не подтверждено; старый реестр сохранён")
	}
	p, e := vpnV2Inventory(raw)
	if e != nil {
		return nil, "", e
	}
	if p.TunHash != o.Hash {
		return nil, "", errors.New("штатный туннель изменён; автоматическое удаление недоступно")
	}
	if p.Route >= 0 && p.RouteHash != o.RouteHash {
		return nil, "", errors.New("владение маршрутом Auto не подтверждено")
	}
	removeAuto := len(p.Auto) > 0 && p.AutoHash == o.AutoHash && !p.AutoOther
	seen := map[string]bool{}
	for _, d := range p.AutoDomains {
		v, ok := o.AutoMembers[d]
		if seen[d] || !ok || v.Group != "Auto_Domains" {
			removeAuto = false
		}
		seen[d] = true
	}
	drop := map[int]bool{}
	for _, i := range p.Tun {
		drop[i] = true
	}
	if p.Route >= 0 {
		drop[p.Route] = true
	}
	// Any reference outside the exact owned stanza and binding means shared
	// or user-managed. It must survive, even when the group was ours at birth.
	autoLines := map[int]bool{}
	for _, i := range p.Auto {
		autoLines[i] = true
	}
	for i, l := range p.Lines {
		if !drop[i] && !autoLines[i] && strings.Contains(strings.ToLower(l), "auto_domains") {
			removeAuto = false
		}
	}
	if removeAuto {
		for _, i := range p.Auto {
			drop[i] = true
		}
	}
	var out []string
	for i, l := range p.Lines {
		if !drop[i] {
			out = append(out, l)
		}
	}
	rest := strings.Join(out, "\n") + "\n"
	if e = retirementNativeSafeMode(rest, "OpkgTun0", true, false); e != nil {
		return nil, "", e
	}
	var cmds []string
	if p.Route >= 0 {
		cmds = append(cmds, "dns-proxy no route object-group Auto_Domains OpkgTun0")
	}
	if removeAuto {
		cmds = append(cmds, "no object-group fqdn Auto_Domains")
	}
	cmds = append(cmds, "no interface OpkgTun0")
	return cmds, rest, nil
}

// The native configurator may omit an empty dns-proxy section after deleting
// its final entry, and reports a timestamp/terminal trailer. Other state is exact.
func retirementComparable(s string) (string, error) {
	s, e := normalizeRetirementRaw(s)
	if e != nil {
		return "", e
	}
	s = strings.ReplaceAll(s, "\ndns-proxy\n!\n", "\n")
	return strings.TrimRight(s, "\n"), nil
}

func describeAutoRetirement(p retirementProjection) {
	for _, cmd := range p.VPN {
		if cmd == "no object-group fqdn Auto_Domains" {
			fmt.Println("Auto_Domains: будет удалён подтверждённый собственный список; остальные списки остаются.")
			return
		}
	}
	fmt.Println("Auto_Domains: список сохранён (принадлежность записей/ссылок не подтверждена или список отсутствует).")
}

type retirementProjection struct {
	ADS, VPN        []string
	AfterADS, After string
	IPReceipts      []ipRetirementReceipt
	VPNOwnership    *vpnOwnership
}

func adsProjectRemovalRaw(raw string, cmds []string) (string, error) {
	raw, e := normalizeRetirementRaw(raw)
	if e != nil {
		return "", e
	}
	var out []string
	dnsScope := false
	for _, l := range strings.Split(strings.TrimSuffix(raw, "\n"), "\n") {
		f := strings.Fields(l)
		if len(f) == 0 {
			out = append(out, l)
			continue
		}
		canon := strings.Join(f, " ")
		top := l[0] != ' ' && l[0] != '\t'
		if top {
			dnsScope = canon == "dns-proxy"
		}
		if dnsScope && !top {
			drop := false
			for _, cmd := range cmds {
				switch {
				case strings.HasPrefix(cmd, "dns-proxy no filter profile "):
					prefix := strings.TrimPrefix(cmd, "dns-proxy no ") + " "
					if strings.HasPrefix(canon, prefix) || canon == strings.TrimSuffix(prefix, " ") {
						drop = true
					}
				case strings.HasPrefix(cmd, "dns-proxy no filter assign "):
					prefix := strings.TrimPrefix(cmd, "dns-proxy no ") + " "
					if strings.HasPrefix(canon, prefix) {
						drop = true
					}
				case cmd == "dns-proxy no filter engine":
					if canon == "filter engine public" {
						drop = true
					}
				}
			}
			if drop {
				continue
			}
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n") + "\n", nil
}
func makeRetirementProjection(raw string, c configuration, vpn, ads bool, vo *vpnOwnership, ao adsOwnership) (retirementProjection, error) {
	p := retirementProjection{AfterADS: raw, After: raw}
	var e error
	if ads {
		lines, e := adsConfigLines(raw)
		if e != nil {
			return p, e
		}
		p.ADS, e = adsRemovalPlan(lines, c.RouterDNS, ao)
		if e != nil {
			return p, e
		}
		p.AfterADS, e = adsProjectRemovalRaw(raw, p.ADS)
		if e != nil {
			return p, e
		}
		p.After = p.AfterADS
	}
	if vpn {
		if vo == nil {
			return p, errors.New("владение VPN неизвестно; штатные настройки сохранены")
		}
		if vo.Schema != 2 {
			return p, errors.New("раздельное владение VPN и списком не подтверждено; старый реестр сохранён")
		}
		var ipCmds []string
		var ipAfter string
		ipCmds, ipAfter, p.IPReceipts, e = projectOwnedIPRetirement(p.AfterADS, c)
		if e != nil {
			return p, e
		}
		p.VPN, p.After, e = vpnRemovalPlan(ipAfter, *vo)
		if e != nil {
			return p, e
		}
		p.VPN = append(ipCmds, p.VPN...)
		p.VPNOwnership = vo
	}
	if e = retirementNativeSafeMode(p.After, c.NativeTunnel, vpn, ads); e != nil {
		return p, e
	}
	return p, nil
}

// Called under domains.lock after validated preflight; actual native command
// responses and full projected configuration are verified before sync save.
func applyOwnedVPNRemoval(c configuration, plan retirementProjection, vpn, ads bool, verifyDNS func(configuration) error) (string, error) {
	if len(plan.VPN) == 0 {
		return "", errors.New("нет плана удаления VPN")
	}
	if e := adsSavedBoundary(c); e != nil {
		return "", e
	}
	txn := nativeListTxn{origin: "native-vpn-retire"}
	read := func() (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		return nativeCommand(ctx, c.NDMC, "show running-config")
	}
	before, e := read()
	if e != nil {
		return "", e
	}
	wantBefore, e := retirementComparable(plan.AfterADS)
	if e != nil {
		return "", e
	}
	gotBefore, e := retirementComparable(before)
	if e != nil || gotBefore != wantBefore {
		return "", errors.New("штатные настройки изменились перед удалением")
	}
	original, e := vpnV2Inventory(before)
	if e != nil {
		return "", e
	}
	for _, cmd := range plan.VPN {
		if cmd == "no object-group fqdn Auto_Domains" || cmd == "no interface OpkgTun0" {
			now, er := read()
			if er != nil {
				return "", er
			}
			if plan.VPNOwnership == nil {
				return "", errors.New("владение VPN не подтверждено")
			}
			check, projection, er := vpnRemovalPlan(now, *plan.VPNOwnership)
			if er != nil {
				return "", er
			}
			if cmd == "no object-group fqdn Auto_Domains" {
				current, er := vpnV2Inventory(now)
				if er != nil {
					return "", er
				}
				group := func(p vpnV2Parts) string {
					var lines []string
					for _, i := range p.Auto {
						lines = append(lines, p.Lines[i])
					}
					return strings.Join(lines, "\n")
				}
				if group(current) != group(original) || len(check) != 2 || check[0] != cmd {
					return "", errors.New("Auto_Domains изменился; удаление списка отменено")
				}
			} else if len(check) != 1 || check[0] != cmd {
				return "", errors.New("зависимости от VPN изменились; удаление туннеля отменено")
			}
			want, er := retirementComparable(plan.After)
			if er != nil {
				return "", er
			}
			got, er := retirementComparable(projection)
			if er != nil || got != want {
				return "", errors.New("штатные настройки изменились; дальнейшее удаление отменено")
			}
		}
		if e := adsNativeCall(c, &txn, cmd); e != nil {
			return "", e
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	post, e := nativeCommand(ctx, c.NDMC, "show running-config")
	if e != nil {
		return "", e
	}
	want, e := retirementComparable(plan.After)
	if e != nil {
		return "", e
	}
	got, e := retirementComparable(post)
	if e != nil || got != want {
		return "", errors.New("удаление VPN/внешняя конфигурация не подтверждены; сохранение отменено")
	}
	if e = retirementNativeSafeMode(post, c.NativeTunnel, vpn, ads); e != nil {
		return "", e
	}
	if e = verifyDNS(c); e != nil {
		return "", e
	}
	if e = adsNativeCall(c, &txn, "copy running-config startup-config"); e != nil {
		return "", e
	}
	if e = releaseOwnedIPRetirement(c, plan.IPReceipts); e != nil {
		return "", e
	}
	if e = os.Remove(vpnOwnershipPath()); e != nil {
		return "", e
	}
	if e = syncPendingDir(vpnOwnershipPath()); e != nil {
		return "", e
	}
	if e = txn.finish(nil); e != nil {
		return "", e
	}
	return post, nil
}
