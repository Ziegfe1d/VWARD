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
	intercept      map[string]bool
}

func adsMigrationExact(lines []string, st adsNativeState, p adsProfile, lan string, own adsOwnership) bool {
	return adsProfileMatches(st, p, lan) && adsTypeOwned(lines, p, own)
}
func planADSMigration(lines []string, lan string, own adsOwnership, honorCustom bool) (adsMigrationPlan, error) {
	return planADSMigrationSelected(lines, lan, own, honorCustom, nil)
}

func planADSMigrationSelected(lines []string, lan string, own adsOwnership, honorCustom bool, selected []string) (adsMigrationPlan, error) {
	plan := adsMigrationPlan{intercept: map[string]bool{}}
	st := adsReadState(lines)
	if st.engine != "public" || !adsProfileMatches(st, adsProfiles[0], lan) {
		return plan, errors.New("ADS не подтверждён")
	}
	hold := func(p adsProfile, why string) { plan.holds = append(plan.holds, p.label+": "+why) }
	targets := map[string]bool{}
	for _, p := range adsProfiles {
		if !adsLegacyVendor(p) || !adsExisting(st, p) || (len(selected) > 0 && !slices.Contains(selected, p.label)) {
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
		intercept := st.profiles[p.name].interceptEnabled
		if d, exists := st.profiles[dest.name]; exists && d.interceptEnabled != intercept {
			hold(p, "целевой профиль имеет другой режим перехвата DNS")
			continue
		}
		if previous, exists := plan.intercept[dest.name]; exists && previous != intercept {
			hold(p, "несовместимые режимы перехвата DNS объединяемых профилей")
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
			plan.intercept[dest.name] = intercept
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
	return adsMigrationReferencesExact(raw, adsProfileRows(lines, p.name), p)
}

func adsMigrationReferencesExact(raw string, rows []string, p adsProfile) bool {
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
		// Keenetic updates this service timestamp after each native write.
		// Ignore only the exact, valid metadata row; keep all real changes.
		const changePrefix = "! $$$ Last change: "
		if stamp, ok := strings.CutPrefix(strings.TrimSuffix(l, "\r"), changePrefix); ok && strings.HasSuffix(stamp, " GMT") {
			if _, err := time.Parse(time.RFC1123, stamp); err == nil {
				scope = false
				continue
			}
		}
		// Keenetic's configuration digest is derived from the native data.
		// It changes even when our only expected edit is a filter profile.
		// Ignore precisely the digest envelope; real rows remain compared.
		const checksumPrefix = "! $$$ Md5 checksum: "
		if checksum, ok := strings.CutPrefix(strings.TrimSuffix(l, "\r"), checksumPrefix); ok && len(checksum) == 32 {
			if _, err := hex.DecodeString(checksum); err == nil {
				scope = false
				continue
			}
		}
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
	return adsMigrationWith(c, apply, adsHome, adsMigrationStart)
}

func adsMigrationStart(c configuration, ps []adsProfile) error {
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
}
func adsMigrationWith(c configuration, apply bool, home string, start func(configuration, []adsProfile) error) error {
	return adsMigrationLegacyWith(c, apply, home, start, nil, "")
}

func adsMigrationLegacyWith(c configuration, apply bool, home string, start func(configuration, []adsProfile) error, labels []string, token string) error {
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
	var plan adsMigrationPlan
	originalOwnership := own
	if len(labels) > 0 {
		labels, e = adsLegacySelection(labels)
		if e != nil {
			return e
		}
		// The token binds the exact inspected native rows, relevant reference
		// checks, recorded ownership and explicit selected labels. No MAC or
		// infrastructure credentials are printed.
		digest, e := adsLegacyToken(raw, own, labels)
		if e != nil {
			return e
		}
		if apply && token != digest {
			return errors.New("настройки изменились или токен не совпадает; повторите --legacy-check")
		}
		own, plan, e = adsLegacyConsentPlan(raw, lines, c.RouterDNS, own, custom, labels)
		if e != nil {
			return e
		}
		for _, label := range labels {
			n := 0
			p, _ := adsProfileByKind(strings.ToLower(label))
			for _, m := range plan.moves {
				if strings.HasSuffix(m.old, " "+p.name) {
					n++
				}
			}
			dest := "TV"
			if label == "HONOR" {
				dest = "MOBILE"
			}
			fmt.Printf("%s → %s: назначений %d; режим перехвата DNS сохраняется; старый профиль будет удалён после проверки нового.\n", label, dest, n)
		}
		if !apply {
			fmt.Printf("Токен: %s\n", digest)
			fmt.Printf("После проверки подтвердите:\nvward ads migrate --legacy-apply %s %s\n", digest, strings.Join(labels, " "))
		}
	} else {
		plan, e = planADSMigration(lines, c.RouterDNS, own, custom)
		if e != nil {
			return e
		}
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
	// Explicitly authorised exact legacy receipts may be needed on restart
	// after a partial native operation. Persist only after new listeners are
	// healthy and the reviewed snapshot is rechecked.
	if len(labels) > 0 {
		currentOwn, oe := readADSOwnership()
		before, be := adsLegacyToken(raw, originalOwnership, labels)
		after, ae := adsLegacyToken(latest, currentOwn, labels)
		if oe != nil || be != nil || ae != nil || before != after {
			return errors.New("журнал владения изменился; миграция отменена")
		}
		if slices.Contains(labels, "HONOR") {
			if _, he := os.Lstat(filepath.Join(home, "honor.rules")); !os.IsNotExist(he) {
				return errors.New("появился локальный honor.rules; миграция отменена")
			}
		}
		if e = writeADSOwnership(own); e != nil {
			return errors.New("журнал согласия не сохранён; назначения не изменены")
		}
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
			if plan.intercept[p.name] {
				cmds = append(cmds, "dns-proxy filter profile "+p.name+" intercept enable")
			}
			for _, cmd := range cmds {
				if e = call(cmd); e != nil {
					return e
				}
			}
			current, e := read()
			if e != nil {
				return fmt.Errorf("создание профиля не подтверждено: %w; назначения сохранены", e)
			}
			currentState := adsReadState(current)
			if !adsProfileMatches(currentState, p, c.RouterDNS) {
				return errors.New("создание профиля не подтверждено: описание или DNS-адрес; назначения сохранены")
			}
			if currentState.profiles[p.name].interceptEnabled != plan.intercept[p.name] {
				return errors.New("создание профиля не подтверждено: режим перехвата DNS; назначения сохранены")
			}
			if !adsMigrationCompare(lines, adsMigrationWithout(current, p)) {
				return errors.New("создание профиля не подтверждено: другие строки ADS изменились; назначения сохранены")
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

// The operator chooses specific legacy names; no automatic adoption by name.
func adsLegacySelection(labels []string) ([]string, error) {
	if len(labels) == 0 || len(labels) > 4 {
		return nil, errors.New("укажите HONOR, TCL, SAMSUNG или LG")
	}
	out := make([]string, 0, len(labels))
	for _, l := range labels {
		p, ok := adsProfileByKind(strings.ToLower(l))
		if !ok || !adsLegacyVendor(p) || slices.Contains(out, p.label) {
			return nil, errors.New("неверный или повторный legacy-профиль")
		}
		out = append(out, p.label)
	}
	sort.Strings(out)
	return out, nil
}
func adsLegacyToken(raw string, own adsOwnership, labels []string) (string, error) {
	// Full configuration snapshot prevents unknown references changing between
	// preview and apply. Hash only, never expose the actual snapshot.
	b, e := json.Marshal(struct {
		Raw    string
		Own    adsOwnership
		Labels []string
	}{raw, own, labels})
	if e != nil {
		return "", e
	}
	return fmt.Sprintf("%x", sha256.Sum256(b)), nil
}

// Build a temporary ownership projection only after explicit, scoped consent.
// If any selected profile or assignment cannot be safely moved, do nothing.
func adsLegacyConsentPlan(raw string, lines []string, lan string, own adsOwnership, custom bool, labels []string) (adsOwnership, adsMigrationPlan, error) {
	st := adsReadState(lines)
	// Copy ownership to avoid changing caller's existing receipt on HOLD.
	verified := adsOwnership{Schema: own.Schema, Engine: own.Engine, Profiles: map[string][]string{}, Assignments: slices.Clone(own.Assignments)}
	for n, rows := range own.Profiles {
		verified.Profiles[n] = slices.Clone(rows)
	}
	fail := func(l, why string) (adsOwnership, adsMigrationPlan, error) {
		return own, adsMigrationPlan{}, fmt.Errorf("HOLD %s: %s; настройки не изменены", l, why)
	}
	for _, l := range labels {
		p, _ := adsProfileByKind(strings.ToLower(l))
		if !adsProfileMatches(st, p, lan) {
			return fail(l, "нет точного стандартного профиля")
		}
		if l == "HONOR" && custom {
			return fail(l, "есть локальный honor.rules")
		}
		rows := adsProfileRows(lines, p.name)
		expected := 2
		if st.profiles[p.name].interceptEnabled {
			expected++
		}
		if slices.Contains(rows, "filter profile "+p.name) {
			expected++
		}
		if len(rows) != expected {
			return fail(l, "нестандартные строки профиля")
		}
		for _, row := range own.Assignments {
			if strings.HasSuffix(row, " "+p.name) && !slices.Contains(lines, row) {
				return fail(l, "сохранённое назначение не совпадает")
			}
		}
		if prior, ok := own.Profiles[p.name]; ok && !slices.Equal(prior, rows) {
			return fail(l, "существующий журнал владения не совпадает")
		}
		refs := slices.Clone(rows)
		for _, row := range lines {
			a := strings.Fields(row)
			if len(a) < 2 || a[0] != "filter" || a[1] != "assign" || !slices.Contains(a[2:], p.name) {
				continue
			}
			if !adsAssignmentSafe(row) || a[5] != p.name {
				return fail(l, "неоднозначное назначение")
			}
			n := 0
			for _, other := range st.assignments {
				if other[2] == a[2] && strings.EqualFold(other[4], a[4]) {
					n++
				}
			}
			if n != 1 {
				return fail(l, "конфликт назначений")
			}
			// Only exact assignments to a selected, explicitly confirmed profile.
			// Retain every assignment outside that scope.
			refs = append(refs, row)
			if !slices.Contains(verified.Assignments, row) {
				verified.Assignments = append(verified.Assignments, row)
			}
		}
		if !adsMigrationReferencesExact(raw, refs, p) {
			return fail(l, "есть сторонние ссылки или неоднозначные строки")
		}
		verified.Profiles[p.name] = rows
	}
	if len(verified.Assignments) > 256 {
		return fail("ADS", "слишком много назначений")
	}
	plan, e := planADSMigrationSelected(lines, lan, verified, custom, labels)
	if e != nil {
		return own, adsMigrationPlan{}, e
	}
	if len(plan.holds) > 0 || len(plan.retire) != len(labels) {
		return fail("ADS", "перенос не подтверждён: "+strings.Join(plan.holds, "; "))
	}
	return verified, plan, nil
}
