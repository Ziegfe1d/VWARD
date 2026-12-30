package main

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Snapshot the same confirmed ownership receipt used by IP sync. Paths are
// derived from known service IDs and configPath, not stored in the plan.
type ipRetirementReceipt struct {
	service string
	state   ipCategoryState
}

// Pure native projection; no router mutation and no ownership edits. Called
// under domains.lock before VPN/Auto stanzas disappear. A receipt proves
// only an exact matching global route, never a competing or overlapping row.
// Foreign routes, including manually configured routes through our own tunnel,
// remain in the projection so the caller's final dependency check can HOLD.
func projectOwnedIPRetirement(raw string, c configuration) ([]string, string, []ipRetirementReceipt, error) {
	dir := filepath.Dir(configPath())
	var receipts []ipRetirementReceipt
	for _, spec := range ipCatalogSpecs {
		s, e := readCatalogIPState(ipCatalogStatePath(dir, spec.name), c.NativeTunnel, spec.name)
		if e != nil {
			return nil, "", nil, e
		}
		if s.Pending {
			return nil, "", nil, errors.New("незавершённое изменение IP; маршруты сохранены")
		}
		if len(s.Owned) > 0 {
			receipts = append(receipts, ipRetirementReceipt{spec.name, s})
		}
	}
	if len(receipts) == 0 {
		return nil, raw, nil, nil
	}
	normalized, e := normalizeRetirementRaw(raw)
	if e != nil {
		return nil, "", nil, e
	}
	snap, e := parseIPCategorySnapshotMode(normalized, c, "__none", true)
	if e != nil {
		return nil, "", nil, e
	}
	// Ownership must be disjoint across all receipts as well as within each.
	var claimed []netip.Prefix
	rows := map[string]bool{}
	var cmds []string
	for _, r := range receipts {
		for _, v := range r.state.Owned {
			p, _ := netip.ParsePrefix(v) // validated by readCatalogIPState
			for _, q := range claimed {
				if p.Overlaps(q) {
					return nil, "", nil, errors.New("владение IP пересекается с другой категорией; маршруты сохранены")
				}
			}
			claimed = append(claimed, p)
			row, e := categoryExact(snap, p)
			if e != nil {
				return nil, "", nil, e
			}
			if row == "" {
				continue
			} // Stale receipt: no native deletion.
			rows[row] = true
			cmds = append(cmds, "no "+strings.TrimSuffix(ipRouteLine(p, c.NativeTunnel), " auto"))
		}
	}
	if len(rows) == 0 {
		return nil, normalized, receipts, nil
	}
	// Preserve unrelated lines byte for byte. Omit a closing marker only
	// when its entire stanza contained exclusively the removed global routes.
	// Do not discard markers from any remaining section or indented scope.
	var out, block []string
	removed, kept := false, false
	count := 0
	for _, line := range strings.Split(strings.TrimSuffix(normalized, "\n"), "\n") {
		if line == "!" {
			if !removed || kept {
				out = append(out, block...)
				out = append(out, line)
			}
			block = nil
			removed = false
			kept = false
			continue
		}
		if rows[line] {
			removed = true
			count++
			continue
		}
		block = append(block, line)
		if strings.TrimSpace(line) != "" {
			kept = true
		}
	}
	out = append(out, block...)
	if count != len(rows) {
		return nil, "", nil, errors.New("неподтверждённое удаление строк IP-маршрутов")
	}
	return cmds, strings.Join(out, "\n") + "\n", receipts, nil
}

// Called only after the parent has verified the full native projection and
// acknowledged the global synchronous save, while native-vpn-retire intent
// remains and domains.lock is held. Validate all receipt state before any
// removal. Leave the global intent intact on any failure, including fsync.
func releaseOwnedIPRetirement(c configuration, receipts []ipRetirementReceipt) error {
	if len(receipts) == 0 {
		return nil
	}
	pending, e := readCatalogPending()
	if e != nil || pending.Service != "native-vpn-retire" {
		return errors.New("неподтверждённый журнал удаления IP-маршрутов")
	}
	dir := filepath.Dir(configPath())
	seen := map[string]bool{}
	var paths []string
	for _, r := range receipts {
		if seen[r.service] || !slices.ContainsFunc(ipCatalogSpecs, func(s ipCatalogSpec) bool { return s.name == r.service }) || r.state.Pending || len(r.state.Owned) == 0 {
			return errors.New("неподтверждённая запись владения IP")
		}
		seen[r.service] = true
		path := ipCatalogStatePath(dir, r.service)
		s, e := readCatalogIPState(path, c.NativeTunnel, r.service)
		if e != nil || s.Schema != r.state.Schema || s.Tunnel != r.state.Tunnel || s.Pending || !slices.Equal(s.Owned, r.state.Owned) {
			return fmt.Errorf("%s: журнал владения IP изменился; освобождение отменено", r.service)
		}
		paths = append(paths, path)
	}
	for _, path := range paths {
		if e := os.Remove(path); e != nil {
			return e
		}
	}
	return syncPendingDir(paths[0])
}
