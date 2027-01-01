package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
)

// Single pinned source, never a union. The default has the exact historical
// 1.x URL, digest, parser limits and filtering policy.
const adsFilterMarker = "selected-filter"
const adsNormalSHA256 = "8bb461808b98ba4b375adb20d14e52792301766b0e29b7fc1bd96ab8294cca7d"
const adsOISDSmallSHA256 = "ae661a9bfc995b230a88c84b8fd5f2eba1f199d6207a27ebc9d1094d4d040b98"

var adsNormal = adsList{"normal", "https://raw.githubusercontent.com/hagezi/dns-blocklists/94496b9731cb83671295f2903556b3d98c503370/wildcard/multi-onlydomains.txt", 260000, 10000}
var adsOISDSmall = adsList{"oisd-small", "https://raw.githubusercontent.com/sjhgvr/oisd/17518f0386632f50646a27bbdd867dd9ef116e17/domainswild2_small.txt", 260000, 10000}

func adsCatalog() []adsList { return []adsList{adsBase, adsNormal, adsOISDSmall} }
func adsListByName(name string) (adsList, bool) {
	for _, l := range adsCatalog() {
		if l.Name == name {
			return l, true
		}
	}
	return adsList{}, false
}
func adsListDigest(l adsList) (string, bool) {
	switch l {
	case adsBase:
		return adsBaseSHA256, true
	case adsNormal:
		return adsNormalSHA256, true
	case adsOISDSmall:
		return adsOISDSmallSHA256, true
	}
	return "", false
}
func adsListLabel(l adsList) string {
	switch l {
	case adsBase:
		return "HaGeZi Pro (241597)"
	case adsNormal:
		return "HaGeZi Normal (196097)"
	case adsOISDSmall:
		return "OISD Small (70760)"
	}
	return "неизвестный"
}
func adsFilterPath(home string, l adsList) string { return filepath.Join(home, l.Name+".txt") }

func adsSelectedListAt(home string) (adsList, error) {
	if e := privateRuntime(home, false); e != nil {
		if os.IsNotExist(e) {
			return adsBase, nil
		}
		return adsList{}, e
	}
	f, e := runtimeFile(filepath.Join(home, adsFilterMarker), os.O_RDONLY)
	if os.IsNotExist(e) {
		return adsBase, nil
	} // old installations: no migration write
	if e != nil {
		return adsList{}, e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, 33))
	if e != nil {
		return adsList{}, e
	}
	if len(b) > 32 {
		return adsList{}, errors.New("ADS: слишком длинный маркер фильтра")
	}
	if l, ok := adsListByName(strings.TrimSuffix(string(b), "\n")); ok {
		return l, nil
	}
	return adsList{}, errors.New("ADS: неизвестный сохранённый фильтр; настройки не изменены")
}

// Same-directory atomic commit; old marker remains untouched until the new
// daemon proves its identity. No failing operation follows successful rename.
func adsWriteFilter(home string, l adsList) error {
	if _, ok := adsListDigest(l); !ok {
		return errors.New("ADS: фильтр отсутствует в каталоге")
	}
	if e := privateRuntime(home, false); e != nil {
		return e
	}
	path := filepath.Join(home, adsFilterMarker)
	if st, e := os.Lstat(path); e == nil {
		if !st.Mode().IsRegular() || !privateRuntimeOwner(st) {
			return errors.New("ADS: неподтверждённый файл выбора")
		}
	} else if !os.IsNotExist(e) {
		return e
	}
	f, e := os.CreateTemp(home, ".filter-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.WriteString(l.Name + "\n"); e == nil {
		e = f.Sync()
	}
	closeErr := f.Close()
	if e != nil {
		return e
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

// Never replace a foreign object by the fetch operation, even if its contents
// fail validation. Cached policy files remain private, as in clean install.
func adsCachePathSafe(path string) error {
	if e := privateRuntime(filepath.Dir(path), false); e != nil {
		return e
	}
	st, e := os.Lstat(path)
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		return e
	}
	if !st.Mode().IsRegular() || !privateRuntimeOwner(st) {
		return errors.New("ADS: неподтверждённый файл списка")
	}
	return nil
}

func adsValidateFilterAt(home string, l adsList, profiles []adsProfile) error {
	base, _, e := adsLoadPinned(adsFilterPath(home, l), l)
	if e != nil {
		return e
	}
	if _, e = adsLoadCustom(filepath.Join(home, "custom.rules")); e != nil {
		return e
	}
	base.ExcludeZone("hihonor.com", "honor.com")
	for _, p := range profiles {
		if _, e = adsExtraAt(p, base, home); e != nil {
			return e
		}
	}
	return nil
}

type adsFilterOps struct {
	validate func(adsList) error
	ready    func(adsList) bool
	stop     func() error
	launch   func(adsList) error
	commit   func(adsList) error
}

func adsFilterTransition(old, next adsList, ops adsFilterOps) error {
	if old == next {
		return nil
	}
	if e := ops.validate(old); e != nil {
		return fmt.Errorf("прежний фильтр не готов к откату: %w", e)
	}
	if e := ops.validate(next); e != nil {
		return fmt.Errorf("новый фильтр не готов: %w", e)
	}
	if !ops.ready(old) {
		return errors.New("ADS: текущее состояние не подтверждено; переключение отменено")
	}
	if e := ops.stop(); e != nil {
		return fmt.Errorf("состояние остановки ADS не подтверждено; прежний выбор сохранён: %w", e)
	}
	rollback := func(cause error) error {
		if e := ops.stop(); e != nil {
			return fmt.Errorf("%w; откат не подтверждён: %v; прежний выбор сохранён", cause, e)
		}
		if e := ops.launch(old); e != nil {
			return fmt.Errorf("%w; не удалось восстановить ADS: %v; прежний выбор сохранён", cause, e)
		}
		if !ops.ready(old) {
			return fmt.Errorf("%w; восстановление ADS не подтверждено, прежний выбор сохранён", cause)
		}
		return fmt.Errorf("%w; прежний фильтр восстановлен", cause)
	}
	if e := ops.launch(next); e != nil {
		return rollback(e)
	}
	if !ops.ready(next) {
		return rollback(errors.New("новый фильтр не подтверждён"))
	}
	if e := ops.commit(next); e != nil {
		return rollback(e)
	}
	return nil
}

func adsFilterUsage() error {
	return errors.New("vward ads filter list|status|check [pro|normal|oisd-small]|select pro|normal|oisd-small|update")
}

func adsFilterReadCLI(args []string) error {
	if len(args) < 1 {
		return adsFilterUsage()
	}
	home := filepath.Join(filepath.Dir(configPath()), "ads")
	tier, e := adsSelectedListAt(home)
	if e != nil {
		return e
	}
	switch args[0] {
	case "list":
		if len(args) != 1 {
			return adsFilterUsage()
		}
		for _, l := range adsCatalog() {
			state := ""
			if l == tier {
				state = " [выбран]"
			}
			fmt.Printf("%s | %s%s\n", l.Name, adsListLabel(l), state)
		}
		return nil
	case "status":
		if len(args) != 1 {
			return adsFilterUsage()
		}
		fmt.Printf("Сохранённый фильтр: %s (%s)\n", tier.Name, adsListLabel(tier))
		// BASE health reports loaded identity; a saved preference alone
		// never proves that the daemon is serving that policy.
		if home == adsHome {
			loaded := false
			if s, err := adsCheck(adsProfiles[0].port); err == nil {
				for _, l := range adsCatalog() {
					if !adsHealthMatchesFor(adsProfiles[0], s, true, l) {
						continue
					}
					loaded = true
					fmt.Println("Работающий фильтр BASE:", l.Name)
					if l != tier {
						fmt.Println("Внимание: сохранённый и работающий фильтры не совпадают; проверьте состояние и ads reload.")
					}
					break
				}
			}
			if !loaded {
				fmt.Println("Работающий фильтр BASE не подтверждён")
			}
		}
		return nil
	case "check":
		if len(args) > 2 {
			return adsFilterUsage()
		}
		if len(args) == 2 {
			var ok bool
			if tier, ok = adsListByName(args[1]); !ok {
				return adsFilterUsage()
			}
		}
		_, n, e := adsLoadPinned(adsFilterPath(home, tier), tier)
		if e != nil {
			return fmt.Errorf("%s: локальный список не проверен: %w", tier.Name, e)
		}
		fmt.Printf("%s: SHA-256 и формат подтверждены, %d доменов\n", tier.Name, n)
		return nil
	default:
		return adsFilterUsage()
	}
}

func adsFilterMutation(c configuration, args []string) error {
	// No live mutation through the staged installer config path.
	if filepath.Join(filepath.Dir(configPath()), "ads") != adsHome {
		return errors.New("ADS: смена фильтра доступна только в установленной конфигурации")
	}
	if len(args) < 1 {
		return adsFilterUsage()
	}
	old, e := adsSelectedListAt(adsHome)
	if e != nil {
		return e
	}
	switch args[0] {
	case "update":
		if len(args) != 1 {
			return adsFilterUsage()
		}
		if e = adsDownloadWith(c, adsFilterPath(adsHome, old), old, true); e != nil {
			return e
		}
		fmt.Println("Закреплённый снимок повторно загружен и проверен; выбор фильтра и DNS-профили не изменены.")
		return nil
	case "select":
		if len(args) != 2 {
			return adsFilterUsage()
		}
		next, ok := adsListByName(args[1])
		if !ok {
			return adsFilterUsage()
		}
		if next == old {
			fmt.Println("Фильтр уже выбран:", old.Name)
			return nil
		}
		st, e := os.Lstat(filepath.Join(adsHome, "enabled"))
		if e != nil || !st.Mode().IsRegular() || !privateRuntimeOwner(st) {
			return errors.New("ADS не включён или состояние неизвестно; сначала подтвердите работу ADS")
		}
		ps, e := adsRequired(c)
		if e != nil {
			return e
		}
		ops := adsFilterOps{
			validate: func(l adsList) error {
				// Preflight only one complete list at a time; the two
				// snapshots never become a combined in-memory policy.
				defer debug.FreeOSMemory()
				if l == next {
					if e := adsDownload(c, adsFilterPath(adsHome, l), l); e != nil {
						return e
					}
				}
				debug.FreeOSMemory()
				return adsValidateFilterAt(adsHome, l, ps)
			},
			ready: func(l adsList) bool { return adsRuntimeSelectedFor(ps, l) && adsReadyFor(c, ps, true, l) },
			stop: func() error {
				if e := adsStop(); e != nil {
					return e
				}
				return adsWaitStopped()
			},
			launch: func(l adsList) error { return adsLaunchFor(c, ps, l) },
			commit: func(l adsList) error { return adsWriteFilter(adsHome, l) },
		}
		if e = adsFilterTransition(old, next, ops); e != nil {
			return e
		}
		fmt.Printf("ADS: фильтр %s подтверждён и сохранён. DNS-профили и назначения не изменены.\n", next.Name)
		return nil
	default:
		return adsFilterUsage()
	}
}
