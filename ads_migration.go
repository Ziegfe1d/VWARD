package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

// Versioned, explicit map. No inference from hostname, device or vendor.
// Preserve old profiles whenever ownership or references are uncertain.
const adsMigrationVersion = "1.0.21"

type adsMigrationMove struct{ old, new string }
type adsMigrationPlan struct {
	create, retire []adsProfile
	moves          []adsMigrationMove
	holds          []string
}

func adsMigrationExact(lines []string, st adsNativeState, p adsProfile, lan string, own adsOwnership) bool {
	return adsProfileMatches(st, p, lan) && adsTypeOwned(lines, p, own) && !st.profiles[p.name].interceptEnabled
}
func planADSMigration(lines []string, lan string, own adsOwnership, honorCustom bool) (adsMigrationPlan, error) {
	var plan adsMigrationPlan
	st := adsReadState(lines)
	if st.engine != "public" || !adsProfileMatches(st, adsProfiles[0], lan) {
		return plan, errors.New("ADS не подтверждён")
	}
	hold := func(p adsProfile, why string) { plan.holds = append(plan.holds, p.label+": "+why) }
	targets := map[string]bool{}
	for _, p := range adsProfiles {
		if !adsLegacyVendor(p) || !adsExisting(st, p) {
			continue
		}
		if !adsMigrationExact(lines, st, p, lan, own) {
			hold(p, "владение/настройки не подтверждены")
			continue
		}
		if p.label == "HONOR" && honorCustom {
			hold(p, "есть локальный honor.rules")
			continue
		}
		kind := "tv"
		if p.label == "HONOR" {
			kind = "mobile"
		}
		dest, _ := adsProfileByKind(kind)
		if adsExisting(st, dest) && !adsMigrationExact(lines, st, dest, lan, own) {
			hold(p, "целевой профиль не подтверждён")
			continue
		}
		if _, _, e := adsPlanSelected(lines, lan, dest, false); e != nil {
			hold(p, "целевой профиль или порт занят")
			continue
		}
		var moves []adsMigrationMove
		unknown := false
		for _, row := range lines {
			a := strings.Fields(row)
			if len(a) < 2 || a[0] != "filter" || a[1] != "assign" {
				continue
			}
			if !slices.Contains(a[2:], p.name) {
				continue
			}
			if !adsAssignmentSafe(row) || !slices.Contains(own.Assignments, row) || a[5] != p.name {
				unknown = true
				continue
			}
			// Reject competing/duplicate assignments to the same host/interface.
			collisions := 0
			for _, other := range st.assignments {
				if other[2] == a[2] && strings.EqualFold(other[4], a[4]) {
					collisions++
				}
			}
			if collisions != 1 {
				unknown = true
				continue
			}
			moves = append(moves, adsMigrationMove{row, strings.Join(a[:5], " ") + " " + dest.name})
		}
		if unknown {
			hold(p, "есть чужие или неоднозначные назначения; старый профиль сохранён")
		}
		if unknown && len(moves) == 0 {
			continue
		}
		// Keep the entire batch bounded; we never split a single migration into
		// surprising repeated saves. A full profile budget is a HOLD, not eviction.
		if !adsExisting(st, dest) && !targets[dest.name] {
			if len(st.profiles)+len(plan.create) >= adsNativeProfileLimit {
				hold(p, "нет свободного DNS-профиля")
				continue
			}
			plan.create = append(plan.create, dest)
			targets[dest.name] = true
		}
		if len(plan.moves)+len(moves) > 256 {
			return adsMigrationPlan{}, errors.New("слишком много назначений; миграция отложена")
		}
		plan.moves = append(plan.moves, moves...)
		if !unknown {
			plan.retire = append(plan.retire, p)
		}
	}
	return plan, nil
}

func adsMigrationRaw(c configuration) (string, []string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	raw, e := nativeCommand(ctx, c.NDMC, "show running-config")
	if e != nil {
		return "", nil, errors.New("running-config не подтверждён")
	}
	lines, e := adsConfigLines(raw)
	return raw, lines, e
}
func adsMigrationCompare(a, b []string) bool {
	a = slices.Clone(a)
	b = slices.Clone(b)
	sort.Strings(a)
	sort.Strings(b)
	return slices.Equal(a, b)
}

// Conservative reference check across the full native config. Raw must be a
// complete validated snapshot. Only exact source rows inside dns-proxy may
// contain the source name. Comments, aliases, policy references all HOLD.
func adsMigrationCanRetire(raw string, lines []string, p adsProfile) bool {
	rows := adsProfileRows(lines, p.name)
	if len(rows) == 0 {
		return false
	}
	scope := false
	seen := 0
	for _, l := range strings.Split(raw, "\n") {
		a := strings.Fields(l)
		if len(a) == 0 {
			continue
		}
		if a[0] == "!" {
			scope = false
			continue
		}
		if l[0] != ' ' && l[0] != '\t' {
			scope = len(a) == 1 && a[0] == "dns-proxy"
		}
		// A non-filter dependency may mention only the listener port
		// rather than the native profile name (e.g. an external upstream).
		// Prefer leaving the legacy profile to guessing reference syntax.
		namesProfile := strings.Contains(strings.ToLower(l), strings.ToLower(p.name))
		namesPort := strings.Contains(l, fmt.Sprint(p.port))
		if !namesProfile && !namesPort {
			continue
		}
		if !scope || !slices.Contains(rows, strings.Join(a, " ")) {
			return false
		}
		seen++
	}
	return seen == len(rows)
}
func adsMigrationOutside(raw string) string {
	var result []string
	scope := false
	for _, l := range strings.Split(raw, "\n") {
		a := strings.Fields(l)
		if len(a) > 0 {
			if a[0] == "!" {
				scope = false
			}
			if l[0] != ' ' && l[0] != '\t' {
				scope = len(a) == 1 && a[0] == "dns-proxy"
			}
			if scope && a[0] == "filter" {
				continue
			}
		}
		result = append(result, l)
	}
	return strings.Join(result, "\n")
}
func adsMigrationWithout(lines []string, p adsProfile) []string {
	var r []string
	for _, l := range lines {
		a := strings.Fields(l)
		if len(a) >= 3 && a[0] == "filter" && a[1] == "profile" && a[2] == p.name {
			continue
		}
		r = append(r, l)
	}
	return r
}

func adsMigration(c configuration, apply bool) error {
	return adsMigrationWith(c, apply, adsHome, func(c configuration, ps []adsProfile) error {
		if e := adsStartWith(c, ps); e != nil {
			return e
		}
		if !adsReady(c, ps, true) {
			return errors.New("слушатели ADS не подтверждены")
		}
		// Prove both ordinary forwarding and blocking on new target types,
		// not just a local health label, before moving any native client.
		var targets []adsProfile
		for _, p := range ps {
			if p.label == "TV" || p.label == "MOBILE" {
				targets = append(targets, p)
			}
		}
		return adsTestProfiles(c, targets)
	})
}
func adsMigrationWith(c configuration, apply bool, home string, start func(configuration, []adsProfile) error) error {
	if _, e := os.Lstat(filepath.Join(home, "enabled")); os.IsNotExist(e) {
		fmt.Println("ADS выключен; миграция не нужна")
		return nil
	} else if e != nil {
		return errors.New("состояние ADS не подтверждено")
	}
	lock, e := beginADSNative(c, false)
	if e != nil {
		return e
	}
	defer lock.Close()
	raw, lines, e := adsMigrationRaw(c)
	if e != nil {
		return e
	}
	own, e := readADSOwnership()
	if e != nil {
		return errors.New("владение ADS не подтверждено")
	}
	_, he := os.Lstat(filepath.Join(home, "honor.rules"))
	custom := !os.IsNotExist(he)
	plan, e := planADSMigration(lines, c.RouterDNS, own, custom)
	if e != nil {
		return e
	}
	fmt.Printf("Миграция ADS %s: новых профилей %d, назначений %d, кандидатов на удаление %d\n", adsMigrationVersion, len(plan.create), len(plan.moves), len(plan.retire))
	for _, h := range plan.holds {
		fmt.Println("HOLD " + h)
	}
	if len(plan.holds) > 0 {
		fmt.Println("Сторонние и неподтверждённые настройки не меняются. Для ручного выбора используйте DNS-профили Keenetic.")
	}
	if !apply || len(plan.create)+len(plan.moves)+len(plan.retire) == 0 {
		return nil
	}
	fmt.Println("TV отличается от старых профилей: широкие правила производителей не перенесены; старые неподтверждённые профили остаются.")
	if e = adsSavedBoundary(c); e != nil {
		return e
	}
	ps, e := adsRequiredFrom(lines, c.RouterDNS, own)
	if e != nil {
		return e
	}
	for _, p := range plan.create {
		if !adsContains(ps, p) {
			ps = append(ps, p)
		}
	}
	// Both old and new listeners are healthy before any native assignment.
	if e = start(c, ps); e != nil {
		return errors.New("новый ADS не подтверждён; назначения не изменены")
	}
	latest, _, e := adsMigrationRaw(c)
	if e != nil || raw != latest {
		return errors.New("running-config изменился, миграция отменена")
	}
	outside := adsMigrationOutside(raw)
	read := func() ([]string, error) {
		r, ls, e := adsMigrationRaw(c)
		if e != nil || adsMigrationOutside(r) != outside {
			return nil, errors.New("сторонняя настройка изменилась; миграция остановлена")
		}
		return ls, nil
	}
	txn := nativeListTxn{origin: "native-ads"}
	call := func(cmd string) error {
		if e := adsNativeCall(c, &txn, cmd); e != nil {
			return errors.New("native ADS операция не подтверждена; журнал сохранён")
		}
		return nil
	}
	save := func() error {
		current, e := read()
		if e != nil || !adsMigrationCompare(lines, current) {
			return errors.New("настройки изменились; сохранение отменено")
		}
		if e := call("copy running-config startup-config"); e != nil {
			return e
		}
		if e := writeADSOwnership(own); e != nil {
			return errors.New("журнал владения не сохранён")
		}
		return txn.finish(nil)
	}
	// Stage targets and durable ownership before any assignment can reference
	// them. A lost ACK here leaves all old DNS assignments intact.
	if len(plan.create) > 0 {
		for _, p := range plan.create {
			cmds, _, e := adsPlanSelected(lines, c.RouterDNS, p, false)
			if e != nil {
				return e
			}
			for _, cmd := range cmds {
				if e = call(cmd); e != nil {
					return e
				}
			}
			current, e := read()
			if e != nil || !adsProfileMatches(adsReadState(current), p, c.RouterDNS) || !adsMigrationCompare(lines, adsMigrationWithout(current, p)) {
				return errors.New("создание профиля не подтверждено; назначения сохранены")
			}
			own.Profiles[p.name] = adsProfileRows(current, p.name)
			lines = current
		}
		// Persist confirmed target identity before startup-config can include
		// new type profiles. If save fails, receipts remain conservative and
		// no client assignment was changed.
		if e = writeADSOwnership(own); e != nil {
			return errors.New("владение целевыми профилями не сохранено")
		}
		if e = save(); e != nil {
			return e
		}
		txn = nativeListTxn{origin: "native-ads"}
	}
	for _, m := range plan.moves {
		current, e := read()
		if e != nil || !adsMigrationCompare(lines, current) {
			return errors.New("настройки изменились; миграция остановлена")
		}
		a := strings.Fields(m.new)
		if e = call("dns-proxy filter assign " + strings.Join(a[2:], " ")); e != nil {
			return e
		}
		expected := slices.Clone(lines)
		idx := slices.Index(expected, m.old)
		if idx < 0 {
			return errors.New("исходное назначение не подтверждено")
		}
		expected[idx] = m.new
		current, e = read()
		if e != nil || !adsMigrationCompare(expected, current) {
			return errors.New("перенос назначения не подтверждён")
		}
		own.Assignments[slices.Index(own.Assignments, m.old)] = m.new
		lines = current
	}
	// No listener is stopped in this transaction. Remove only exact and
	// unreferenced native rows, keeping old ports until next normal resume.
	for _, p := range plan.retire {
		raw, current, e := adsMigrationRaw(c)
		if e != nil || adsMigrationOutside(raw) != outside || !adsMigrationCompare(lines, current) {
			return errors.New("настройки изменились; старый профиль сохранён")
		}
		if !adsMigrationCanRetire(raw, current, p) {
			fmt.Println("HOLD " + p.label + ": есть другие ссылки")
			continue
		}
		if !adsMigrationExact(current, adsReadState(current), p, c.RouterDNS, own) {
			return errors.New("старый профиль изменён")
		}
		if e = call("dns-proxy no filter profile " + p.name); e != nil {
			return e
		}
		expected := adsMigrationWithout(current, p)
		current, e = read()
		if e != nil || !adsMigrationCompare(expected, current) {
			return errors.New("удаление профиля не подтверждено")
		}
		delete(own.Profiles, p.name)
		lines = current
	}
	if txn.marked {
		if e = save(); e != nil {
			return e
		}
	}
	fmt.Println("Миграция ADS подтверждена; DNS слушатели оставлены до следующего штатного запуска.")
	return nil
}
