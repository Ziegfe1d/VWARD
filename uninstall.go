package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Removal of native objects cannot be inferred from names: the installer can
// adopt existing groups/interface/DoH, and user rules may reference them.
// This operation only retires the three exact managed executable files.
const retiredDir = "/opt/etc/vward-v1/retired"
const retiredMarker = "/opt/etc/vward-v1/retired/state"
const retireState = "VWARD files retired; configuration and native state retained\n"

type retirementEntry struct{ active, saved, hash string }

var retireNames = []retirementEntry{
	{"/opt/etc/init.d/S95vward1", "S95vward1", "c67d838ff6149dfcf47716df5b8bd386f5885c513bab7f6d4d2a65c201890d2e"},
	{"/opt/share/vward-v1/hardware-probe.sh", "hardware-probe.sh", "3248881d6f1e5551db28e06ff9f4f13bda2ceb929bc3ffed9ac8707c990f3a56"},
	{"/opt/bin/vward", "vward", ""},
}

func retirementGuard() error {
	if _, e := os.Lstat(retiredMarker); e == nil {
		return errors.New("VWARD выведен из эксплуатации; сначала восстановите файлы")
	} else if !os.IsNotExist(e) {
		return e
	}
	return nil
}

// Conservative global token search: not only dns-proxy, but also scoped
// policies, static routes, generic references and foreign ADS endpoints.
// Unknown/partial snapshots are refused rather than guessed safe.
func retirementNativeSafe(raw, tunnel string) error {
	if !safeGroup(tunnel) {
		return errors.New("неподтверждённое имя туннеля")
	}
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	if strings.ContainsAny(raw, "\x00\r") {
		return errors.New("неподтверждённый running-config")
	}
	if _, e := adsConfigLines(raw); e != nil {
		return e
	}
	if _, e := parseNativeLists(raw); e != nil {
		return e
	}
	lines := strings.Split(strings.Trim(raw, "\n"), "\n")
	if len(lines) < 2 || strings.TrimSpace(lines[len(lines)-1]) != "!" {
		return errors.New("обрезанный running-config")
	}
	// Every top-level stanza must close, even unrelated ones. No native writes.
	open := false
	inTunnel := false
	tunnelCount := 0
	var prefixes []netip.Prefix
	var otherLines []string
	for _, line := range lines {
		a := strings.Fields(line)
		if len(a) == 0 {
			continue
		}
		if a[0] == "!" {
			if len(a) != 1 {
				return errors.New("неподтверждённая граница раздела")
			}
			open = false
			inTunnel = false
			continue
		}
		top := line[0] != ' ' && line[0] != '\t'
		if top {
			if open {
				return errors.New("незавершённый раздел running-config")
			}
			open = true
		} else if !open {
			return errors.New("неподтверждённый раздел running-config")
		}
		// Permit the interface declaration itself, but preserve its contents.
		declaration := top && len(a) == 2 && a[0] == "interface" && strings.EqualFold(a[1], tunnel)
		if declaration {
			tunnelCount++
			if tunnelCount > 1 {
				return errors.New("повтор интерфейса VPN")
			}
			inTunnel = true
		}
		if inTunnel && len(a) >= 2 && a[0] == "ip" && a[1] == "address" {
			var p netip.Prefix
			var e error
			switch len(a) {
			case 3:
				p, e = netip.ParsePrefix(a[2])
			case 4:
				var addr netip.Addr
				addr, e = netip.ParseAddr(a[2])
				mask := net.ParseIP(a[3]).To4()
				if e == nil && addr.Is4() && mask != nil {
					ones, total := net.IPMask(mask).Size()
					if total != 32 {
						e = errors.New("неверная маска VPN")
					} else {
						p = netip.PrefixFrom(addr, ones)
					}
				} else {
					e = errors.New("неверный адрес VPN")
				}
			default:
				e = errors.New("неизвестный адрес VPN")
			}
			if e != nil || !p.IsValid() || !p.Addr().Is4() || p.Bits() < 1 {
				return errors.New("неподтверждённая подсеть VPN")
			}
			prefixes = append(prefixes, p.Masked())
		}
		if inTunnel && a[0] == "ipv6" {
			return errors.New("IPv6-настройки туннеля требуют отдельной проверки")
		}
		if !inTunnel {
			otherLines = append(otherLines, line)
		}
		lower := strings.ToLower(line)
		if !declaration && strings.Contains(lower, strings.ToLower(tunnel)) {
			return errors.New("штатная конфигурация ещё ссылается на VPN; маршруты сохранены")
		}
		if strings.Contains(lower, "route rule") {
			return errors.New("неподтверждённое нативное правило маршрутизации")
		}
		if strings.Contains(lower, "vward_ads") || strings.Contains(lower, "vward ads") {
			return errors.New("штатная конфигурация ещё содержит ADS")
		}
		for _, port := range []string{"15353", "15354", "15355", "15356", "15357"} {
			if strings.Contains(lower, port) {
				return errors.New("возможна зависимость от порта ADS")
			}
		}
	}
	// A static gateway may refer to a tunnel subnet without spelling its name.
	if tunnelCount > 0 && len(prefixes) != 1 {
		return errors.New("неподтверждённая подсеть VPN")
	}
	if len(prefixes) == 0 {
		prefixes = append(prefixes, netip.MustParsePrefix("198.18.0.0/30"))
	}
	for _, line := range otherLines {
		for _, token := range strings.Fields(line) {
			token = strings.Trim(token, "\"'(),;")
			if addr, e := netip.ParseAddr(token); e == nil {
				for _, p := range prefixes {
					if p.Contains(addr) {
						return errors.New("возможна ссылка на адрес VPN")
					}
				}
			}
			if q, e := netip.ParsePrefix(token); e == nil {
				for _, p := range prefixes {
					if q.Bits() >= p.Bits() && p.Contains(q.Addr()) {
						return errors.New("возможна ссылка на подсеть VPN")
					}
				}
			}
		}
	}
	return nil
}

func retirementLock(path string) (*os.File, error) {
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return nil, e
	}
	st, e := os.Lstat(filepath.Dir(path))
	if e != nil || !st.IsDir() {
		return nil, errors.New("неподтверждённый каталог блокировки")
	}
	f, e := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if e != nil {
		return nil, e
	}
	if e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		f.Close()
		return nil, errors.New("VWARD или ADS ещё работает; остановите и повторите")
	}
	return f, nil
}
func retirementExact(path, hash string, self os.FileInfo) error {
	st, e := os.Lstat(path)
	if e != nil {
		return e
	}
	if !st.Mode().IsRegular() {
		return errors.New("необычный тип файла; ничего не удалено")
	}
	if hash == "" {
		if self == nil || !os.SameFile(st, self) {
			return errors.New("неподтверждённый бинарник VWARD")
		}
		return nil
	}
	b, e := os.ReadFile(path)
	if e != nil {
		return e
	}
	if fmt.Sprintf("%x", sha256.Sum256(b)) != hash {
		return errors.New("изменённый файл; ничего не удалено")
	}
	return nil
}
func retireCLI(c configuration, args []string) error {
	if len(args) != 1 || (args[0] != "--check" && args[0] != "--apply") {
		return errors.New("vward uninstall --check | --apply")
	}
	if os.Geteuid() != 0 || os.Getenv("VWARD_CONFIG") != "" || c.NativeTunnel != "OpkgTun0" || c.Tunnel != "opkgtun0" || c.Runtime != "/tmp/vward1" || c.NDMC != "/bin/ndmc" || c.Xray != "/opt/bin/xray" {
		return errors.New("нестандартная конфигурация; автоматическое удаление недоступно")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	initial, e := nativeCommand(ctx, c.NDMC, "show running-config")
	if e != nil {
		return e
	}
	if e = retirementNativeSafe(initial, c.NativeTunnel); e != nil {
		return e
	}
	// Refuse rather than deactivating live routes or ADS. User must first
	// transfer dependent routes and run ADS off under their own direction.
	for _, path := range []string{filepath.Join(adsHome, "enabled"), filepath.Join(adsHome, "engine-owned")} {
		if _, e := os.Lstat(path); !os.IsNotExist(e) {
			return errors.New("состояние ADS не подтверждено как выключенное")
		}
	}
	for _, p := range []string{filepath.Join(c.Runtime, "daemon.lock"), filepath.Join(c.Runtime, "domains.lock"), filepath.Join(adsRuntime, "cli.lock"), filepath.Join(adsRuntime, "lock")} {
		f, e := retirementLock(p)
		if e != nil {
			return e
		}
		defer f.Close()
	}
	for _, path := range []string{filepath.Join(adsHome, "enabled"), filepath.Join(adsHome, "engine-owned")} {
		if _, e := os.Lstat(path); !os.IsNotExist(e) {
			return errors.New("состояние ADS не подтверждено как выключенное")
		}
	}
	raw, e := nativeCommand(ctx, c.NDMC, "show running-config")
	if e != nil {
		return e
	}
	if initial != raw {
		return errors.New("running-config изменился; повторите в окне обслуживания")
	}
	if e = retirementNativeSafe(raw, c.NativeTunnel); e != nil {
		return e
	}
	current, e := os.Executable()
	if e != nil {
		return e
	}
	self, e := os.Stat(current)
	if e != nil {
		return e
	}

	if e = retirementProcessesSafe("/proc", self, os.Getpid(), filepath.Join(c.Runtime, "xray.json"), c.Xray); e != nil {
		return e
	}
	// Read back twice while VWARD's own writers are locked. External native admin
	// activity still requires an exclusive maintenance window; do not mutate it.
	raw2, e := nativeCommand(ctx, c.NDMC, "show running-config")
	if e != nil {
		return e
	}
	if raw != raw2 {
		return errors.New("running-config изменился; повторите в окне обслуживания")
	}
	if e = retirementFiles(retiredDir, retireNames, self, args[0] == "--apply", false); e != nil {
		return e
	}
	if args[0] == "--check" {
		fmt.Println("Проверки пройдены: VWARD остановлен, ADS выключен, зависимости не найдены; штатные настройки и Xray будут сохранены")
		return nil
	}
	fmt.Println("VWARD удалён из активной установки. Xray, данные и все штатные настройки сохранены. Файлы восстановления: " + retiredDir)
	return nil
}

// Detect a custom VWARD instance with another lock or orphaned managed Xray.
// Other Xray instances are intentionally left alone; only the VWARD runtime
// config path denotes a possible dependency. Do not expose process arguments.
func retirementProcessesSafe(proc string, self os.FileInfo, ownPID int, managedConfig, xray string) error {
	entries, e := os.ReadDir(proc)
	if e != nil {
		return e
	}
	xrayInfo, e := os.Stat(xray)
	if e != nil {
		return errors.New("неподтверждённый Xray")
	}
	for _, entry := range entries {
		pid, e := strconv.Atoi(entry.Name())
		if e != nil || pid <= 0 || pid == ownPID {
			continue
		}
		dir := filepath.Join(proc, entry.Name())
		exe, e := os.Stat(filepath.Join(dir, "exe"))
		if os.IsNotExist(e) {
			continue
		}
		if e != nil {
			return errors.New("неподтверждённый список процессов")
		}
		if os.SameFile(exe, self) {
			return errors.New("обнаружен другой процесс VWARD")
		}
		if !os.SameFile(exe, xrayInfo) {
			continue
		}
		b, e := os.ReadFile(filepath.Join(dir, "cmdline"))
		if os.IsNotExist(e) {
			continue
		}
		if e != nil {
			return errors.New("неподтверждённый процесс Xray")
		}
		for _, arg := range strings.Split(string(b), "\x00") {
			if arg == managedConfig || strings.HasSuffix(arg, "="+managedConfig) {
				return errors.New("обнаружен Xray с конфигурацией VWARD")
			}
		}
	}
	return nil
}

func syncRetirementDir(path string) error {
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	defer f.Close()
	return f.Sync()
}

// State is durable before active names change. Binary moves last on retirement
// and first on restoration; retry from either binary path is possible.
func retirementFiles(dir string, entries []retirementEntry, self os.FileInfo, apply, restore bool) error {
	marker := filepath.Join(dir, "state")
	state, e := os.ReadFile(marker)
	pending := e == nil
	if pending && string(state) != retireState {
		return errors.New("неподтверждённое состояние удаления")
	}
	if !pending && !os.IsNotExist(e) {
		return e
	}
	if st, e := os.Lstat(dir); e == nil {
		if !st.IsDir() || st.Mode().Perm() != 0700 {
			return errors.New("неподтверждённый каталог восстановления")
		}
		if !pending {
			names, e := os.ReadDir(dir)
			if e != nil {
				return e
			}
			if len(names) != 0 {
				return errors.New("непустой каталог восстановления")
			}
		}
	} else if !os.IsNotExist(e) {
		return e
	}
	if pending {
		allowed := map[string]bool{"state": true}
		for _, entry := range entries {
			allowed[entry.saved] = true
		}
		names, e := os.ReadDir(dir)
		if e != nil {
			return e
		}
		for _, name := range names {
			if !allowed[name.Name()] {
				return errors.New("посторонний файл в каталоге восстановления")
			}
		}
		st, e := os.Lstat(marker)
		if e != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 {
			return errors.New("неподтверждённый маркер восстановления")
		}
	}
	if restore && !pending {
		return errors.New("нет подтверждённого маркера удаления")
	}
	for _, entry := range entries {
		activeErr := retirementExact(entry.active, entry.hash, self)
		saved := filepath.Join(dir, entry.saved)
		_, savedErr := os.Lstat(saved)
		if activeErr == nil && os.IsNotExist(savedErr) {
			continue
		}
		if pending && os.IsNotExist(activeErr) && retirementExact(saved, entry.hash, self) == nil {
			continue
		}
		return errors.New("неподтверждённые или конфликтующие файлы: " + entry.active)
	}
	if !apply {
		return nil
	}
	if !pending {
		if e = os.Mkdir(dir, 0700); e != nil && !os.IsExist(e) {
			return e
		}
		f, e := os.OpenFile(marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return e
		}
		if _, e = f.WriteString(retireState); e == nil {
			e = f.Sync()
		}
		ce := f.Close()
		if e != nil {
			return e
		}
		if ce != nil {
			return ce
		}
		if e = syncRetirementDir(dir); e != nil {
			return e
		}
		if e = syncRetirementDir(filepath.Dir(dir)); e != nil {
			return e
		}
	}
	for n := range entries {
		entry := entries[n]
		from, to := entry.active, filepath.Join(dir, entry.saved)
		if restore {
			entry = entries[len(entries)-1-n]
			from, to = filepath.Join(dir, entry.saved), entry.active
		}
		if _, e := os.Lstat(from); os.IsNotExist(e) {
			continue
		} else if e != nil {
			return e
		}
		if _, e := os.Lstat(to); !os.IsNotExist(e) {
			return errors.New("файл назначения уже существует")
		}
		if e = os.Rename(from, to); e != nil {
			return e
		}
		if e = syncRetirementDir(filepath.Dir(from)); e != nil {
			return e
		}
		if e = syncRetirementDir(filepath.Dir(to)); e != nil {
			return e
		}
	}
	if restore {
		if e = os.Remove(marker); e != nil {
			return e
		}
		if e = syncRetirementDir(dir); e != nil {
			return e
		}
		if e = os.Remove(dir); e != nil {
			return e
		}
		return syncRetirementDir(filepath.Dir(dir))
	}
	return nil
}

func restoreRetired(c configuration, args []string) error {
	if len(args) != 1 || args[0] != "--apply" || os.Geteuid() != 0 || os.Getenv("VWARD_CONFIG") != "" || c.Runtime != "/tmp/vward1" {
		return errors.New("vward restore --apply (root, штатная конфигурация)")
	}
	for _, p := range []string{filepath.Join(c.Runtime, "daemon.lock"), filepath.Join(c.Runtime, "domains.lock"), filepath.Join(adsRuntime, "cli.lock"), filepath.Join(adsRuntime, "lock")} {
		f, e := retirementLock(p)
		if e != nil {
			return e
		}
		defer f.Close()
	}
	current, e := os.Executable()
	if e != nil {
		return e
	}
	self, e := os.Stat(current)
	if e != nil {
		return e
	}
	if e = retirementFiles(retiredDir, retireNames, self, true, true); e != nil {
		return e
	}
	fmt.Println("Файлы VWARD восстановлены, настройки и Xray не изменены. Для запуска: vward start")
	return nil
}
