package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/miekg/dns"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"vward/internal/dnsfilter"
)

const adsHome = "/opt/etc/vward-v1/ads"
const adsRuntime = "/tmp/vward-ads"
const adsLog = "/opt/var/log/vward-ads.log"

type adsProfile struct {
	name, label string
	port        int
}

var adsProfiles = []adsProfile{
	{"VWARD_ADS", "BASE", 15353}, {"VWARD_ADS_HONOR", "HONOR", 15354},
	{"VWARD_ADS_TCL", "TCL", 15355}, {"VWARD_ADS_SAMSUNG", "SAMSUNG", 15356},
	{"VWARD_ADS_LG", "LG", 15357},
	{"VWARD_ADS_TV", "TV", 15358},
	{"VWARD_ADS_MOBILE", "MOBILE", 15359},
	{"VWARD_ADS_IOT", "IOT", 15360},
}

const adsNativeProfileLimit = 8

func adsNewType(p adsProfile) bool { return p.label == "TV" || p.label == "MOBILE" || p.label == "IOT" }
func adsLegacyVendor(p adsProfile) bool {
	return p.label == "HONOR" || p.label == "TCL" || p.label == "SAMSUNG" || p.label == "LG"
}

const adsProfileKinds = "base|tv|mobile|iot|honor|tcl|samsung|lg"

func adsProfileByKind(kind string) (adsProfile, bool) {
	for _, p := range adsProfiles {
		if strings.EqualFold(kind, p.label) {
			return p, true
		}
	}
	return adsProfile{}, false
}
func adsContains(ps []adsProfile, p adsProfile) bool {
	for _, x := range ps {
		if x == p {
			return true
		}
	}
	return false
}
func adsExtra(p adsProfile, base *dnsfilter.Policy) (*dnsfilter.Policy, error) {
	return adsExtraAt(p, base, adsHome)
}
func adsExtraAt(p adsProfile, base *dnsfilter.Policy, home string) (*dnsfilter.Policy, error) {
	var raw string
	var reader io.Reader
	switch p.label {
	case "HONOR":
		raw = adsHonorRules
		if f, e := os.Open(filepath.Join(home, "honor.rules")); e == nil {
			defer f.Close()
			// Parse already bounds bytes and token length. Stream the optional
			// legacy file instead of allocating it in full before validation.
			reader = io.MultiReader(strings.NewReader(raw+"\n"), f)
		} else if !os.IsNotExist(e) {
			return nil, e
		}
	case "TCL":
		raw = adsTCLRules
	case "SAMSUNG":
		raw = adsSamsungRules
	case "LG":
		raw = adsLGRules
	case "TV":
		raw = adsTVTypeRules
	case "MOBILE":
		raw = adsHonorRules // already verified exact telemetry; not honor.rules.
	case "IOT":
		// No guessed vendor telemetry. A private, opt-in exact rules file
		// applies to this profile only, never to the shared BASE policy.
		x, e := adsLoadIoTRules(filepath.Join(home, "iot.rules"))
		if e != nil {
			return nil, e
		}
		if x != nil {
			x.PruneCovered(base)
		}
		return x, nil
	}
	if reader == nil {
		reader = strings.NewReader(raw)
	}
	x, e := dnsfilter.Parse(reader)
	if e != nil {
		return nil, e
	}
	x.PruneCovered(base)
	return x, nil
}

// Optional local-only exact domain rules. No watchers or automatic network
// requests, bounded file and explicit validation before restarting ADS.
func adsLoadCustom(path string) (*dnsfilter.Policy, error) {
	f, e := os.Open(path)
	if os.IsNotExist(e) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	defer f.Close()
	return adsParseExactRules(f, "custom.rules", false)
}

// The IoT file is intentionally local-only. Reject symlinks, non-regular
// files, insecure mode and ownership before reading any potentially
// sensitive device hostnames. O_NONBLOCK prevents waiting on a FIFO.
func adsLoadIoTRules(path string) (*dnsfilter.Policy, error) {
	f, e := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if os.IsNotExist(e) {
		return nil, nil
	}
	if e != nil {
		return nil, fmt.Errorf("iot.rules: неверный файл: %w", e)
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil {
		return nil, e
	}
	owner, ok := st.Sys().(*syscall.Stat_t)
	if !st.Mode().IsRegular() || st.Mode().Perm() != 0600 || st.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 || !ok || owner.Uid != uint32(os.Geteuid()) {
		return nil, errors.New("iot.rules: обычный собственный файл с правами 0600")
	}
	if st.Size() > 65536 {
		return nil, errors.New("некорректный размер iot.rules")
	}
	return adsParseExactRules(f, "iot.rules", true)
}

func adsParseExactRules(r io.Reader, file string, protected bool) (*dnsfilter.Policy, error) {
	b, e := io.ReadAll(io.LimitReader(r, 65537))
	if e != nil || len(b) > 65536 {
		return nil, fmt.Errorf("некорректный размер %s", file)
	}
	count := 0
	for _, line := range strings.Split(string(b), "\n") {
		a := strings.Fields(line)
		if len(a) == 0 || strings.HasPrefix(a[0], "#") {
			continue
		}
		count++
		if count > 512 || len(a) != 3 || a[1] != "exact" {
			return nil, fmt.Errorf("%s: только до 512 точных правил", file)
		}
		if protected {
			name := dnsfilter.NormalizeName(a[2])
			if a[0] == "block" && (adsProtected(name) || name == "yandex.ru") {
				return nil, errors.New("iot.rules: блокировка защищённого сервисного имени запрещена")
			}
			// Keep the fixed positive blocking probe stable. User exceptions
			// still remain possible for other exact names, and the historical
			// all-profile custom.rules contract is not altered by this check.
			if a[0] == "allow" && name == "googleads.g.doubleclick.net" {
				return nil, errors.New("iot.rules: контрольное имя DNS-теста изменять нельзя")
			}
		}
	}
	return dnsfilter.Parse(strings.NewReader(string(b)))
}
func adsLoad(path string, max, min int) (*dnsfilter.Policy, int, error) {
	f, e := os.Open(path)
	if e != nil {
		return nil, 0, e
	}
	defer f.Close()
	return adsParseDomains(f, max, min)
}

// Verify the cached snapshot too, not only newly downloaded data.
func adsLoadPinned(path string, l adsList) (*dnsfilter.Policy, int, error) {
	expected, ok := adsListDigest(l)
	if !ok {
		return nil, 0, errors.New("список отсутствует в закреплённом каталоге")
	}
	if e := adsCachePathSafe(path); e != nil {
		return nil, 0, e
	}
	f, e := runtimeFile(path, os.O_RDONLY)
	if e != nil {
		return nil, 0, e
	}
	defer f.Close()
	h := sha256.New()
	p, n, e := adsParseDomains(io.TeeReader(f, h), l.Max, l.Min)
	if e != nil {
		return nil, 0, e
	}
	if fmt.Sprintf("%x", h.Sum(nil)) != expected {
		return nil, 0, errors.New("контрольная сумма списка не совпадает")
	}
	return p, n, nil
}
func adsDownload(c configuration, path string, l adsList) error {
	return adsDownloadWith(c, path, l, false)
}
func adsDownloadWith(c configuration, path string, l adsList, force bool) error {
	expected, ok := adsListDigest(l)
	if !ok {
		return errors.New("список отсутствует в закреплённом каталоге")
	}
	if e := adsCachePathSafe(path); e != nil {
		return e
	}
	// Unlike the historical pro.txt (already owned by VWARD), the two
	// new catalogue paths may collide with a previously foreign file.
	// Never overwrite an unverified existing object under a new name.
	existing := false
	if l != adsBase {
		if _, e := os.Lstat(path); e == nil {
			existing = true
			if _, _, e = adsLoadPinned(path, l); e != nil {
				return fmt.Errorf("%s: существующий список не подтверждён; файл не изменён: %w", l.Name, e)
			}
			if !force {
				return nil
			}
			debug.FreeOSMemory()
		} else if !os.IsNotExist(e) {
			return e
		}
	} else if !force {
		if _, _, e := adsLoadPinned(path, l); e == nil {
			return nil
		}
		debug.FreeOSMemory()
	}
	f, e := os.CreateTemp(filepath.Dir(path), ".list-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	defer f.Close()
	req, e := http.NewRequest("GET", l.URL, nil)
	if e != nil {
		return e
	}
	req.Header.Set("User-Agent", "VWARD ADS/"+version)
	wan := c.WAN
	if !c.hasVPN() {
		wan = ""
	}
	client := httpClient(wan, "", 45*time.Second)
	// Public list URLs are HTTPS; reject non-HTTPS redirections.
	client.CheckRedirect = func(r *http.Request, prev []*http.Request) error {
		if r.URL.Scheme != "https" || r.URL.Host != req.URL.Host || len(prev) > 4 {
			return http.ErrUseLastResponse
		}
		return nil
	}
	res, e := client.Do(req)
	if e != nil {
		return fmt.Errorf("не загрузился список %s", l.Name)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("список %s: HTTP %d", l.Name, res.StatusCode)
	}
	digest := sha256.New()
	n, e := io.Copy(io.MultiWriter(f, digest), io.LimitReader(res.Body, dnsfilter.MaxRuleBytes+1))
	if e != nil || n > dnsfilter.MaxRuleBytes {
		return errors.New("некорректный размер списка")
	}
	if fmt.Sprintf("%x", digest.Sum(nil)) != expected {
		return errors.New("контрольная сумма списка не совпадает")
	}
	if e = f.Sync(); e != nil {
		return e
	}
	if e = f.Close(); e != nil {
		return e
	}
	if _, n, e := adsLoad(f.Name(), l.Max, l.Min); e != nil {
		return fmt.Errorf("%s: %w", l.Name, e)
	} else {
		fmt.Printf("VWARD ADS: %s, %d доменов\n", l.Name, n)
	}
	if e = adsCachePathSafe(path); e != nil {
		return e
	}
	if l != adsBase {
		if existing {
			// A pinned update of an already valid source verifies the
			// same snapshot; no rewrite or flash wear is necessary.
			_, _, e = adsLoadPinned(path, l)
			if e != nil {
				return fmt.Errorf("%s: список изменился во время проверки; файл не заменён: %w", l.Name, e)
			}
			return nil
		}
		// First installation is atomic and refuses late collisions;
		// the verified temporary link is removed by the defer above.
		if e = os.Link(f.Name(), path); e != nil {
			return fmt.Errorf("%s: не удалось безопасно сохранить новый список: %w", l.Name, e)
		}
		return nil
	}
	return os.Rename(f.Name(), path)
}
func adsLists(c configuration) error { return adsListsAt(c, adsHome) }
func adsListsAt(c configuration, home string) error {
	if e := os.MkdirAll(home, 0700); e != nil {
		return e
	}
	tier, e := adsSelectedListAt(home)
	if e != nil {
		return e
	}
	fmt.Println("VWARD ADS: основной список", tier.Name)
	return adsDownload(c, adsFilterPath(home, tier), tier)
}
func adsRun(c configuration, profiles []adsProfile) error {
	tier, e := adsSelectedListAt(adsHome)
	if e != nil {
		return e
	}
	return adsRunFor(c, profiles, tier)
}
func adsRunFor(c configuration, profiles []adsProfile, tier adsList) error {
	if e := privateRuntime(adsRuntime, true); e != nil {
		return e
	}
	lock, e := runtimeFile(filepath.Join(adsRuntime, "lock"), os.O_CREATE|os.O_RDWR)
	if e != nil {
		return e
	}
	defer lock.Close()
	if e = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		return errors.New("ADS уже запущен")
	}
	if e = retirementGuard(); e != nil {
		return e
	}
	base, num, e := adsLoadPinned(adsFilterPath(adsHome, tier), tier)
	if e != nil {
		return e
	}
	local, e := adsLoadCustom(filepath.Join(adsHome, "custom.rules"))
	if e != nil {
		return e
	}
	vendorRemoved := base.ExcludeZone("hihonor.com", "honor.com")
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer cancel()
	var servers []*proxy.Proxy
	defer func() {
		for _, p := range servers {
			d, stop := context.WithTimeout(context.Background(), 3*time.Second)
			_ = p.Shutdown(d)
			stop()
		}
	}()
	policyGroup := &adsPolicyGroup{base: base, local: local}
	// Load the complete selected policy set before any listener starts.
	// The local policy control remains unavailable until all start.
	for _, pr := range profiles {
		extra, e := adsExtra(pr, base)
		if e != nil {
			return e
		}
		policyGroup.extras = append(policyGroup.extras, extra)
	}
	defer policyGroup.ready.Store(false)
	for i, pr := range profiles {
		extra := policyGroup.extras[i]
		up, e := adsUpstreams()
		if e != nil {
			return e
		}
		lan, e := netip.ParseAddr(c.RouterDNS)
		if e != nil || !lan.Is4() || lan.IsLoopback() || lan.IsUnspecified() {
			return errors.New("неверный LAN DNS адрес роутера")
		}
		var gate func(string) bool
		if pr.label == "BASE" {
			gate = policyGroup.blocked
		}
		srv, e := newADSProxyWithPolicyGate(lan, pr.port, adsHealthTierFor(pr, tier), base, extra, &adsCounters{}, up, gate, local)
		if e != nil {
			for _, u := range up {
				_ = u.Close()
			}
			return e
		}
		if e = srv.Start(ctx); e != nil {
			for _, u := range up {
				_ = u.Close()
			}
			return e
		}
		servers = append(servers, srv)
	}
	pidfile := filepath.Join(adsRuntime, "pid")
	if e = runtimeWrite(pidfile, []byte(strconv.Itoa(os.Getpid()))); e != nil {
		return e
	}
	defer os.Remove(pidfile)
	policyGroup.ready.Store(true)
	fmt.Printf("VWARD ADS: %s %d domains (%d HONOR entries moved out), %d selected profiles\n", tier.Name, num-vendorRemoved, vendorRemoved, len(profiles))
	<-ctx.Done()
	return nil
}
func adsHealthTier(p adsProfile) string { return adsHealthTierFor(p, adsBase) }
func adsHealthTierFor(p adsProfile, tier adsList) string {
	return tier.Name + "/" + p.label + "/profile-v2/v" + version
}
func adsHealthMatches(p adsProfile, s string, current bool) bool {
	return adsHealthMatchesFor(p, s, current, adsBase)
}
func adsHealthMatchesFor(p adsProfile, s string, current bool, tier adsList) bool {
	if strings.HasPrefix(s, adsHealthTierFor(p, tier)+" ") {
		return true
	}
	if current {
		return false
	}
	// Keep readiness compatibility with earlier legacy ADS releases. New
	// types did not exist then and must advertise a VWARD type identity.
	if !adsNewType(p) {
		return true
	}
	for _, listed := range adsCatalog() {
		prefix := listed.Name + "/" + p.label + "/profile-v2"
		if strings.HasPrefix(s, prefix+" ") || strings.HasPrefix(s, prefix+"/v") {
			return true
		}
	}
	return false
}
func adsReady(c configuration, profiles []adsProfile, current bool) bool {
	tier, e := adsSelectedListAt(adsHome)
	return e == nil && adsReadyFor(c, profiles, current, tier)
}
func adsReadyFor(c configuration, profiles []adsProfile, current bool, tier adsList) bool {
	for _, p := range profiles {
		s, e := adsCheckAt(c.RouterDNS, p.port)
		if e != nil || !adsHealthMatchesFor(p, s, current, tier) {
			return false
		}
	}
	return true
}
func adsAllReady(c configuration) bool {
	ps, e := adsRequired(c)
	return e == nil && adsReady(c, ps, true)
}
func adsWaitStopped() error {
	if e := privateRuntime(adsRuntime, false); e != nil {
		if os.IsNotExist(e) {
			return nil
		}
		return e
	}
	for i := 0; i < 15; i++ {
		f, e := runtimeFile(filepath.Join(adsRuntime, "lock"), os.O_CREATE|os.O_RDWR)
		if e == nil {
			e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
			f.Close()
			if e == nil {
				return nil
			}
		}
		time.Sleep(time.Second)
	}
	return errors.New("ADS не остановлен")
}
func adsLaunch(c configuration, profiles []adsProfile) error {
	tier, e := adsSelectedListAt(adsHome)
	if e != nil {
		return e
	}
	return adsLaunchFor(c, profiles, tier)
}
func adsLaunchFor(c configuration, profiles []adsProfile, tier adsList) error {
	if _, ok := adsListDigest(tier); !ok {
		return errors.New("неизвестный закреплённый фильтр")
	}
	self, e := os.Executable()
	if e != nil {
		return e
	}
	f, e := os.OpenFile(adsLog, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	defer f.Close()
	args := []string{"ads", "run", "--filter", tier.Name}
	for _, p := range profiles {
		args = append(args, p.label)
	}
	proc := exec.Command(self, args...)
	proc.Stdout = f
	proc.Stderr = f
	proc.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if e = proc.Start(); e != nil {
		return e
	}
	_ = proc.Process.Release()
	for n := 0; n < 15; n++ {
		if adsReadyFor(c, profiles, true, tier) {
			return nil
		}
		time.Sleep(time.Second)
	}
	return errors.New("ADS не запустился; проверьте журнал")
}
func adsSameExecutable(pid int) bool {
	a, e := os.Stat("/proc/self/exe")
	if e != nil {
		return false
	}
	b, e := os.Stat(fmt.Sprintf("/proc/%d/exe", pid))
	return e == nil && os.SameFile(a, b)
}
func adsRuntimeSelected(profiles []adsProfile) bool {
	tier, e := adsSelectedListAt(adsHome)
	return e == nil && adsRuntimeSelectedFor(profiles, tier)
}
func adsRuntimeSelectedFor(profiles []adsProfile, tier adsList) bool {
	b, e := readRuntimePID(adsRuntime)
	if e != nil {
		return false
	}
	pid, e := strconv.Atoi(string(b))
	if e != nil || pid < 2 {
		return false
	}
	b, e = os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if e != nil {
		return false
	}
	args := strings.Split(strings.TrimRight(string(b), "\x00"), "\x00")
	if len(args) < 3 || filepath.Base(args[0]) != "vward" || args[1] != "ads" || args[2] != "run" {
		return false
	}
	loaded := adsBase
	labels := args[3:]
	if len(labels) >= 2 && labels[0] == "--filter" {
		var ok bool
		loaded, ok = adsListByName(labels[1])
		if !ok {
			return false
		}
		labels = labels[2:]
	}
	if loaded != tier || len(labels) != len(profiles) {
		return false
	}
	// An atomic replacement can leave the old executable live at the same
	// argv path, even after an interrupted same-version update. Require the
	// running ADS process to have the exact current executable inode.
	if !adsSameExecutable(pid) {
		return false
	}
	for _, p := range profiles {
		found := false
		for _, arg := range labels {
			if arg == p.label {
				found = true
			}
		}
		if !found {
			return false
		}
	}
	return true
}
func adsCheckPort(lan netip.Addr, p adsProfile) error {
	for _, host := range []string{"127.0.0.1", lan.String()} {
		addr := net.JoinHostPort(host, strconv.Itoa(p.port))
		tcp, e := net.Listen("tcp4", addr)
		if e != nil {
			return e
		}
		udp, e := net.ListenPacket("udp4", addr)
		tcp.Close()
		if e != nil {
			return e
		}
		udp.Close()
	}
	return nil
}
func adsStartWith(c configuration, profiles []adsProfile, force ...bool) error {
	tier, e := adsSelectedListAt(adsHome)
	if e != nil {
		return e
	}
	if (len(force) == 0 || !force[0]) && adsRuntimeSelectedFor(profiles, tier) && adsReadyFor(c, profiles, true, tier) {
		return nil
	}
	lan, e := netip.ParseAddr(c.RouterDNS)
	if e != nil || !lan.Is4() || lan.IsUnspecified() || lan.IsLoopback() {
		return errors.New("неверный LAN DNS адрес роутера")
	}
	// Parse the cached base once. A missing/invalid list is downloaded and
	// verified before disrupting the old process.
	base, _, e := adsLoadPinned(adsFilterPath(adsHome, tier), tier)
	if e != nil {
		if e = adsLists(c); e != nil {
			return e
		}
		base, _, e = adsLoadPinned(adsFilterPath(adsHome, tier), tier)
		if e != nil {
			return e
		}
	}
	if _, e = adsLoadCustom(filepath.Join(adsHome, "custom.rules")); e != nil {
		return e
	}
	base.ExcludeZone("hihonor.com", "honor.com")
	for _, p := range profiles {
		if _, e = adsExtra(p, base); e != nil {
			return e
		}
	}
	base = nil
	debug.FreeOSMemory()
	if e = privateRuntime(adsRuntime, true); e != nil {
		return e
	}
	old := []adsProfile{}
	for _, p := range profiles {
		if adsReady(c, []adsProfile{p}, false) {
			old = append(old, p)
		} else if e = adsCheckPort(lan, p); e != nil {
			return fmt.Errorf("порт ADS %d занят или LAN недоступен: %w", p.port, e)
		}
	}
	if e = adsStop(); e != nil {
		return e
	}
	if e = adsWaitStopped(); e != nil {
		return e
	}
	if e = adsLaunchFor(c, profiles, tier); e == nil {
		return nil
	}
	if len(old) > 0 {
		if se := adsStop(); se == nil && adsWaitStopped() == nil {
			if re := adsLaunchFor(c, old, tier); re != nil {
				return fmt.Errorf("%w; восстановление ADS: %v", e, re)
			}
		}
	}
	return e
}
func adsStart(c configuration) error {
	ps, e := adsRequired(c)
	if e != nil {
		return e
	}
	return adsStartWith(c, ps)
}
func adsStop() error {
	b, e := readRuntimePID(adsRuntime)
	if e != nil {
		if os.IsNotExist(e) {
			return nil
		}
		return e
	}
	pid, e := strconv.Atoi(string(b))
	if e != nil || pid < 2 {
		return errors.New("неверный PID ADS")
	}
	cmd, e := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if e != nil {
		return nil
	}
	a := strings.Split(string(cmd), "\x00")
	if len(a) < 3 || a[1] != "ads" || a[2] != "run" || filepath.Base(a[0]) != "vward" {
		return errors.New("PID не принадлежит ADS")
	}
	return syscall.Kill(pid, syscall.SIGTERM)
}
func adsStatus() {
	for _, p := range adsProfiles {
		if s, e := adsCheck(p.port); e == nil && adsHealthMatches(p, s, false) {
			fmt.Printf("VWARD ADS %s: %s\n", p.label, s)
		} else {
			fmt.Printf("VWARD ADS %s: выкл\n", p.label)
		}
	}
}
func adsOwned(n string) bool {
	for _, p := range adsProfiles {
		if n == p.name {
			return true
		}
	}
	return false
}
func adsConfig(c configuration) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	s, e := nativeCommand(ctx, c.NDMC, "show running-config")
	if e != nil {
		return nil, e
	}
	return adsConfigLines(s)
}
func adsConfigLines(raw string) ([]string, error) {
	var out []string
	scan := bufio.NewScanner(strings.NewReader(raw))
	scan.Buffer(make([]byte, 4096), 1024*1024)
	framed, recognized, dnsScope := false, false, false
	for scan.Scan() {
		line := scan.Text()
		a := strings.Fields(line)
		if len(a) == 0 {
			continue
		}
		if a[0] == "!" {
			framed = true
			dnsScope = false
			continue
		}
		top := line[0] != ' ' && line[0] != '\t'
		if top {
			if dnsScope {
				return nil, errors.New("незавершённый раздел dns-proxy")
			}
			dnsScope = len(a) == 1 && a[0] == "dns-proxy"
			switch a[0] {
			case "dns-proxy", "interface", "system", "ip", "object-group", "user", "hostname":
				recognized = true
			}
		} else if dnsScope && a[0] == "filter" {
			out = append(out, strings.Join(a, " "))
		}
	}
	if e := scan.Err(); e != nil {
		return nil, e
	}
	if !framed || !recognized || dnsScope {
		return nil, errors.New("ответ не похож на running-config")
	}
	return out, nil
}
func adsNDM(c configuration, cmd string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	out, e := nativeCommand(ctx, c.NDMC, cmd)
	if e == nil && strings.Contains(strings.ToLower(out), "not found") {
		return errors.New("недопустимая команда ndmc")
	}
	return e
}

type adsNativeProfile struct {
	descriptions, upstreams []string
	interceptEnabled        bool
	unknown                 bool
}
type adsNativeState struct {
	engine       string
	profiles     map[string]*adsNativeProfile
	assignments  [][]string
	homeAssigned bool
}

func adsReadState(lines []string) adsNativeState {
	st := adsNativeState{profiles: map[string]*adsNativeProfile{}}
	for _, l := range lines {
		a := strings.Fields(l)
		if len(a) < 3 || a[0] != "filter" {
			continue
		}
		switch a[1] {
		case "engine":
			st.engine = a[2]
		case "profile":
			n := a[2]
			p := st.profiles[n]
			if p == nil {
				p = &adsNativeProfile{}
				st.profiles[n] = p
			}
			if len(a) == 3 {
				continue
			}
			if a[3] == "description" && len(a) >= 5 {
				p.descriptions = append(p.descriptions, strings.Trim(strings.Join(a[4:], " "), "\""))
				continue
			}
			if len(a) == 6 && a[4] == "upstream" {
				p.upstreams = append(p.upstreams, a[3]+" "+a[5])
				continue
			}
			// KeeneticOS native transit DNS interception is an independent
			// profile option. Accept exactly the documented readback row;
			// it does not change the required description or sole upstream.
			if len(a) == 5 && a[3] == "intercept" && a[4] == "enable" && !p.interceptEnabled {
				p.interceptEnabled = true
				continue
			}
			p.unknown = true
		case "assign":
			if len(a) >= 6 {
				st.assignments = append(st.assignments, a)
				if a[2] == "interface" && (strings.EqualFold(a[4], "Home") || strings.EqualFold(a[4], "Bridge0")) {
					st.homeAssigned = true
				}
			}
		}
	}
	return st
}
func adsProfileMatches(st adsNativeState, p adsProfile, lan string) bool {
	x := st.profiles[p.name]
	return x != nil && !x.unknown && len(x.descriptions) == 1 && x.descriptions[0] == "VWARD ADS "+p.label && len(x.upstreams) == 1 && x.upstreams[0] == fmt.Sprintf("dns53 %s:%d", lan, p.port)
}
func adsExisting(st adsNativeState, p adsProfile) bool {
	for name := range st.profiles {
		if strings.EqualFold(name, p.name) {
			return true
		}
	}
	return false
}
func adsTypeOwned(lines []string, p adsProfile, own adsOwnership) bool {
	rows, ok := own.Profiles[p.name]
	return ok && len(rows) > 0 && slices.Equal(rows, adsProfileRows(lines, p.name))
}

// Legacy profiles predate the ownership receipt and remain compatible.
// New type profiles require exact receipts; never infer ancestry from names.
func adsUpstreamUsesPort(u, lan string, p adsProfile) bool {
	return u == fmt.Sprintf("dns53 %s:%d", lan, p.port) || u == fmt.Sprintf("dns53 127.0.0.1:%d", p.port)
}
func adsPortReferenced(st adsNativeState, lan string, p adsProfile) bool {
	for _, profile := range st.profiles {
		for _, u := range profile.upstreams {
			if adsUpstreamUsesPort(u, lan, p) {
				return true
			}
		}
	}
	return false
}

// Check only a declared VWARD ADS runtime (including the old executable
// during upgrade). No polling and no access on the DNS request path.
func adsPreviouslyRunsType(p adsProfile) bool {
	b, e := readRuntimePID(adsRuntime)
	if e != nil {
		return false
	}
	pid, e := strconv.Atoi(strings.TrimSpace(string(b)))
	if e != nil || pid < 2 {
		return false
	}
	b, e = os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if e != nil {
		return false
	}
	a := strings.Split(strings.TrimRight(string(b), "\x00"), "\x00")
	return len(a) >= 4 && filepath.Base(a[0]) == "vward" && a[1] == "ads" && a[2] == "run" && slices.Contains(a[3:], p.label)
}
func adsTypeOwnership(lines []string, lan string) (adsOwnership, error) {
	st := adsReadState(lines)
	need := false
	for _, p := range adsProfiles {
		if adsNewType(p) && (adsExisting(st, p) || adsPortReferenced(st, lan, p)) {
			need = true
			break
		}
	}
	if !need {
		return adsOwnership{}, nil
	}
	own, e := readADSOwnership()
	if e != nil {
		return own, e
	}
	for _, p := range adsProfiles {
		if adsNewType(p) && adsPortReferenced(st, lan, p) && adsPreviouslyRunsType(p) && !adsTypeOwned(lines, p, own) {
			return own, errors.New("работающий профиль типа ADS имеет неподтверждённую зависимость; перезапуск отменён")
		}
	}
	return own, nil
}
func adsRequiredFrom(lines []string, lan string, ownership ...adsOwnership) ([]adsProfile, error) {
	st := adsReadState(lines)
	ps := []adsProfile{adsProfiles[0]}
	wasOwned := func(p adsProfile) bool { return len(ownership) == 1 && len(ownership[0].Profiles[p.name]) > 0 }
	for _, p := range adsProfiles {
		if adsProfileMatches(st, p, lan) {
			if adsNewType(p) && (len(ownership) != 1 || !adsTypeOwned(lines, p, ownership[0])) {
				return nil, errors.New("владение профилем типа ADS не подтверждено; настройки сохранены")
			}
			if !adsContains(ps, p) {
				ps = append(ps, p)
			}
		} else if adsExisting(st, p) && (!adsNewType(p) || wasOwned(p)) {
			for name, x := range st.profiles {
				if !strings.EqualFold(name, p.name) {
					continue
				}
				for _, u := range x.upstreams {
					if adsUpstreamUsesPort(u, lan, p) {
						return nil, errors.New("неподтверждённый профиль использует локальный ADS")
					}
				}
			}
		}
	}
	// A custom-named profile can also use one of our native listener ports.
	// Never silently stop that listener or reinterpret its policy.
	for name, x := range st.profiles {
		for _, u := range x.upstreams {
			for _, p := range adsProfiles {
				if adsUpstreamUsesPort(u, lan, p) && name != p.name && (!adsNewType(p) || adsContains(ps, p) || wasOwned(p)) {
					return nil, errors.New("сторонний DNS-профиль использует локальный ADS")
				}
			}
		}
	}
	return ps, nil
}
func adsRequired(c configuration) ([]adsProfile, error) {
	lines, e := adsConfig(c)
	if e != nil {
		return nil, e
	}
	own, e := adsTypeOwnership(lines, c.RouterDNS)
	if e != nil {
		return nil, e
	}
	return adsRequiredFrom(lines, c.RouterDNS, own)
}
func adsPlanSelected(lines []string, routerDNS string, requested adsProfile, home bool) (commands []string, ownEngine bool, err error) {
	ip, e := netip.ParseAddr(routerDNS)
	if e != nil || !ip.Is4() || ip.IsLoopback() || ip.IsUnspecified() {
		return nil, false, errors.New("нужен LAN DNS адрес роутера")
	}
	st := adsReadState(lines)
	if st.engine != "" && st.engine != "public" {
		return nil, false, errors.New("уже работает другой DNS-фильтр; его настройки не изменены")
	}
	// Explicit creation must not claim a future port already referenced by a
	// foreign native profile, even when it currently has no local listener.
	if adsNewType(requested) {
		for name, profile := range st.profiles {
			if name != requested.name {
				for _, u := range profile.upstreams {
					if adsUpstreamUsesPort(u, routerDNS, requested) {
						return nil, false, errors.New("сторонний DNS-профиль использует порт выбранного типа; настройки сохранены")
					}
				}
			}
		}
	}
	if adsExisting(st, requested) {
		if !adsProfileMatches(st, requested, routerDNS) {
			return nil, false, errors.New("имя DNS-профиля занято")
		}
	} else {
		if len(st.profiles) >= adsNativeProfileLimit {
			return nil, false, errors.New("недостаточно свободных профилей DNS Keenetic")
		}
		commands = append(commands, "dns-proxy filter profile "+requested.name, "dns-proxy filter profile "+requested.name+" description \"VWARD ADS "+requested.label+"\"",
			fmt.Sprintf("dns-proxy filter profile %s dns53 upstream %s:%d", requested.name, routerDNS, requested.port))
	}
	if home && !st.homeAssigned {
		commands = append(commands, "dns-proxy filter assign interface profile Home VWARD_ADS")
	}
	if st.engine == "" {
		commands = append(commands, "dns-proxy filter engine public")
		ownEngine = true
	}
	return
}
func adsPlanOn(lines []string, routerDNS string) ([]string, bool, error) {
	return adsPlanSelected(lines, routerDNS, adsProfiles[0], true)
}
func adsInstallCheckFrom(lines []string, lan string, fresh bool, ownership ...adsOwnership) error {
	if _, _, e := adsPlanOn(lines, lan); e != nil {
		return e
	}
	st := adsReadState(lines)
	if fresh {
		for _, p := range adsProfiles {
			if adsExisting(st, p) && (!adsNewType(p) || adsProfileMatches(st, p, lan)) {
				return errors.New("существующий DNS-профиль VWARD не принадлежит новой установке")
			}
		}
	}
	_, e := adsRequiredFrom(lines, lan, ownership...)
	return e
}
func adsInstallCheck(c configuration, fresh bool) error {
	lines, e := adsConfig(c)
	if e != nil {
		return e
	}
	own, e := adsTypeOwnership(lines, c.RouterDNS)
	if e != nil {
		return e
	}
	if e = adsInstallCheckFrom(lines, c.RouterDNS, fresh, own); e != nil {
		return e
	}
	if fresh {
		if e = adsSavedBoundary(c); e != nil {
			return e
		}
	}
	ps, e := adsRequiredFrom(lines, c.RouterDNS, own)
	if e != nil {
		return e
	}
	lan, e := netip.ParseAddr(c.RouterDNS)
	if e != nil {
		return e
	}
	for _, p := range ps {
		if !fresh && adsReady(c, []adsProfile{p}, false) {
			continue
		}
		if e = adsCheckPort(lan, p); e != nil {
			return fmt.Errorf("порт ADS %d занят или LAN недоступен: %w", p.port, e)
		}
	}
	return nil
}
func adsNativeOn(c configuration) error { return adsNativeOnMode(c, false) }
func adsNativeOnMode(c configuration, during bool) error {
	if _, e := adsConfig(c); e != nil {
		return e
	}
	lock, e := beginADSNative(c, during)
	if e != nil {
		return e
	}
	defer lock.Close()
	lines, e := adsConfig(c)
	if e != nil {
		return e
	}
	cmds, ownEngine, e := adsPlanOn(lines, c.RouterDNS)
	if e != nil {
		return e
	}
	own, e := readADSOwnership()
	if e != nil {
		return e
	}
	prior := adsReadState(lines)
	if during {
		for _, p := range adsProfiles {
			stored, ok := own.Profiles[p.name]
			if adsNewType(p) && !adsProfileMatches(prior, p, c.RouterDNS) && !ok {
				continue
			}
			if adsExisting(prior, p) && (!ok || !slices.Equal(stored, adsProfileRows(lines, p.name))) {
				return errors.New("профиль ADS появился без подтверждения владения")
			}
		}
	}
	if len(cmds) == 0 {
		return nil
	}
	if during {
		if e = adsSavedBoundary(c); e != nil {
			return e
		}
	}
	txn := nativeListTxn{origin: "native-ads"}
	for _, cmd := range cmds {
		if e = adsNativeCall(c, &txn, cmd); e != nil {
			return e
		}
	}
	lines, e = adsConfig(c)
	if e != nil {
		return e
	}
	pending, _, e := adsPlanOn(lines, c.RouterDNS)
	if e != nil || len(pending) != 0 {
		return errors.New("штатная конфигурация VWARD ADS не подтверждена")
	}
	if !adsExisting(prior, adsProfiles[0]) {
		own.Profiles[adsProfiles[0].name] = adsProfileRows(lines, adsProfiles[0].name)
	}
	if !prior.homeAssigned {
		for _, l := range lines {
			if l == "filter assign interface profile Home VWARD_ADS" && !slices.Contains(own.Assignments, l) {
				own.Assignments = append(own.Assignments, l)
			}
		}
	}
	own.Engine = own.Engine || ownEngine
	saveCmd := "system configuration save"
	if during {
		saveCmd = "copy running-config startup-config"
	}
	if e = adsNativeCall(c, &txn, saveCmd); e != nil {
		return e
	}
	if e = writeADSOwnership(own); e != nil {
		return e
	}
	if ownEngine {
		if e = os.WriteFile(filepath.Join(adsHome, "engine-owned"), []byte("public\n"), 0600); e != nil {
			return e
		}
	}
	return txn.finish(nil)
}
func adsNativeOff(c configuration) error {
	if _, e := adsConfig(c); e != nil {
		return e
	}
	lock, e := beginADSNative(c, false)
	if e != nil {
		return e
	}
	defer lock.Close()
	return adsNativeOffLocked(c)
}
func adsNativeOffLocked(c configuration) error { return adsNativeOffWith(c, adsOrdinaryDNS) }
func adsNativeOffWith(c configuration, verifyDNS func(configuration) error) error {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	raw, e := nativeCommand(ctx, c.NDMC, "show running-config")
	if e != nil {
		return e
	}
	lines, e := adsConfigLines(raw)
	if e != nil {
		return e
	}
	own, e := readADSOwnership()
	if e != nil {
		return e
	}
	cmds, e := adsRemovalPlan(lines, c.RouterDNS, own)
	if e != nil {
		return e
	}
	projected, e := adsProjectRemovalRaw(raw, cmds)
	if e != nil {
		return e
	}
	if e = retirementNativeSafeMode(projected, c.NativeTunnel, false, true); e != nil {
		return e
	}
	if len(cmds) == 0 {
		return nil
	}
	if e = adsSavedBoundary(c); e != nil {
		return e
	}
	txn := nativeListTxn{origin: "native-ads"}
	for _, cmd := range cmds {
		if e = adsNativeCall(c, &txn, cmd); e != nil {
			return e
		}
	}
	post, e := nativeCommand(ctx, c.NDMC, "show running-config")
	if e != nil {
		return e
	}
	want, e := retirementComparable(projected)
	if e != nil {
		return e
	}
	got, e := retirementComparable(post)
	if e != nil || got != want {
		return errors.New("изменились сторонние настройки; сохранение ADS отменено")
	}
	if e = retirementNativeSafeMode(post, c.NativeTunnel, false, true); e != nil {
		return e
	}
	if e = verifyDNS(c); e != nil {
		return e
	}
	if e = adsNativeCall(c, &txn, "copy running-config startup-config"); e != nil {
		return e
	}
	if e = writeADSOwnership(adsOwnership{Schema: 1, Profiles: map[string][]string{}}); e != nil {
		return e
	}
	_ = os.Remove(filepath.Join(filepath.Dir(configPath()), "ads", "engine-owned"))
	return txn.finish(nil)
}
func adsProfileCreate(c configuration, kind string) error {
	p, ok := adsProfileByKind(kind)
	if !ok {
		return errors.New("профиль " + adsProfileKinds)
	}
	lines, e := adsConfig(c)
	if e != nil {
		return e
	}
	st := adsReadState(lines)
	if st.engine != "public" || !adsProfileMatches(st, adsProfiles[0], c.RouterDNS) {
		return errors.New("сначала включите VWARD ADS")
	}
	cmds, _, e := adsPlanSelected(lines, c.RouterDNS, p, false)
	if e != nil {
		return e
	}
	typeOwn, e := adsTypeOwnership(lines, c.RouterDNS)
	if e != nil {
		return e
	}
	ps, e := adsRequiredFrom(lines, c.RouterDNS, typeOwn)
	if e != nil {
		return e
	}
	if !adsContains(ps, p) {
		ps = append(ps, p)
	}
	// Do not restart a working ADS to create an optional profile while a
	// previously interrupted native write is already on HOLD.
	if e = catalogMutationGuard(c); e != nil {
		return e
	}
	if e = adsStartWith(c, ps); e != nil {
		return e
	}
	if len(cmds) == 0 {
		return nil
	}
	lock, e := beginADSNative(c, false)
	if e != nil {
		return e
	}
	defer lock.Close()
	latest, e := adsConfig(c)
	if e != nil {
		return e
	}
	if !slices.Equal(lines, latest) {
		return errors.New("DNS-конфигурация изменилась; создание отменено")
	}
	own, e := readADSOwnership()
	if e != nil {
		return e
	}
	txn := nativeListTxn{origin: "native-ads"}
	for _, cmd := range cmds {
		if e = adsNativeCall(c, &txn, cmd); e != nil {
			return e
		}
	}
	lines, e = adsConfig(c)
	if e != nil {
		return e
	}
	pending, _, e := adsPlanSelected(lines, c.RouterDNS, p, false)
	if e != nil || len(pending) != 0 {
		return errors.New("создание DNS-профиля не подтверждено")
	}
	own.Profiles[p.name] = adsProfileRows(lines, p.name)
	if e = adsNativeCall(c, &txn, "system configuration save"); e != nil {
		return e
	}
	if e = writeADSOwnership(own); e != nil {
		return e
	}
	return txn.finish(nil)
}
func adsPlanRemove(lines []string, lan string, p adsProfile) (string, error) {
	if p.label == "BASE" {
		return "", errors.New("BASE выключается через ads off")
	}
	st := adsReadState(lines)
	if !adsExisting(st, p) {
		return "", nil
	}
	if !adsProfileMatches(st, p, lan) {
		return "", errors.New("принадлежность профиля не подтверждена")
	}
	for _, a := range st.assignments {
		if strings.EqualFold(a[5], p.name) {
			return "", errors.New("профиль назначен устройству или сегменту; сначала смените назначение")
		}
	}
	for name, x := range st.profiles {
		if name != p.name {
			for _, u := range x.upstreams {
				if adsUpstreamUsesPort(u, lan, p) {
					return "", errors.New("сторонний DNS-профиль использует этот слушатель; удаление отменено")
				}
			}
		}
	}
	return "dns-proxy no filter profile " + p.name, nil
}
func adsProfileRemove(c configuration, kind string) error {
	p, ok := adsProfileByKind(kind)
	if !ok {
		return errors.New("неизвестный профиль")
	}
	lines, e := adsConfig(c)
	if e != nil {
		return e
	}
	cmd, e := adsPlanRemove(lines, c.RouterDNS, p)
	if e != nil || cmd == "" {
		return e
	}
	lock, e := beginADSNative(c, false)
	if e != nil {
		return e
	}
	defer lock.Close()
	latest, e := adsConfig(c)
	if e != nil {
		return e
	}
	if !slices.Equal(lines, latest) {
		return errors.New("DNS-конфигурация изменилась; удаление отменено")
	}
	own, e := readADSOwnership()
	if e != nil {
		return e
	}
	if !slices.Equal(own.Profiles[p.name], adsProfileRows(lines, p.name)) {
		return errors.New("владение DNS-профилем не подтверждено")
	}
	txn := nativeListTxn{origin: "native-ads"}
	if e = adsNativeCall(c, &txn, cmd); e != nil {
		return e
	}
	lines, e = adsConfig(c)
	if e != nil {
		return e
	}
	if adsExisting(adsReadState(lines), p) {
		return errors.New("удаление профиля не подтверждено")
	}
	if e = adsNativeCall(c, &txn, "system configuration save"); e != nil {
		return e
	}
	delete(own.Profiles, p.name)
	if e = writeADSOwnership(own); e != nil {
		return e
	}
	if e = txn.finish(nil); e != nil {
		return e
	}
	if _, e = os.Stat(filepath.Join(adsHome, "enabled")); e == nil {
		return adsStart(c)
	}
	return nil
}
func adsCLILock() (*os.File, error) {
	if e := privateRuntime(adsRuntime, true); e != nil {
		return nil, e
	}
	f, e := runtimeFile(filepath.Join(adsRuntime, "cli.lock"), os.O_CREATE|os.O_RDWR)
	if e != nil {
		return nil, e
	}
	if e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		f.Close()
		return nil, errors.New("ADS занят")
	}
	return f, nil
}
func adsListProfiles(c configuration) error {
	lines, e := adsConfig(c)
	if e != nil {
		return e
	}
	st := adsReadState(lines)
	own, _ := adsTypeOwnership(lines, c.RouterDNS)
	fmt.Printf("Штатных DNS-профилей Keenetic: %d/%d\n", len(st.profiles), adsNativeProfileLimit)
	ps := []adsProfile{adsProfiles[0]}
	for _, p := range adsProfiles {
		if adsNewType(p) {
			ps = append(ps, p)
		}
	}
	for _, p := range adsProfiles {
		if adsLegacyVendor(p) {
			ps = append(ps, p)
		}
	}
	for _, p := range ps {
		kind := "тип устройства"
		if adsLegacyVendor(p) {
			kind = "legacy (совместимость)"
		}
		if p.label == "BASE" {
			kind = "универсальный"
		}
		if p.label == "IOT" {
			kind = "тип устройства, BASE + локальные точные правила"
		}
		state := "не создан"
		if adsExisting(st, p) {
			state = "имя занято/не подтверждено"
			if adsProfileMatches(st, p, c.RouterDNS) {
				state = "профиль настроен"
				if adsNewType(p) && !adsTypeOwned(lines, p, own) {
					state = "совпадает по настройке, владение неизвестно"
				}
			}
		}
		fmt.Printf("%s | %s | порт %d | %s\n", strings.ToLower(p.label), kind, p.port, state)
	}
	return nil
}
func adsCLI(c configuration, args []string) error {
	if len(args) > 0 && args[0] == "filter" {
		if len(args) < 2 {
			return adsFilterUsage()
		}
		switch args[1] {
		case "list", "status", "check":
			return adsFilterReadCLI(args[1:])
		}
	}
	if len(args) > 0 && args[0] == "iot-rules" {
		if len(args) != 2 || args[1] != "check" {
			return errors.New("vward ads iot-rules check")
		}
		x, e := adsLoadIoTRules(filepath.Join(filepath.Dir(configPath()), "ads", "iot.rules"))
		if e != nil {
			return e
		}
		if x == nil {
			fmt.Println("IOT: iot.rules отсутствует; действуют только правила BASE")
		} else {
			fmt.Println("IOT: iot.rules проверен; для применения нужен ads reload")
		}
		return nil
	}
	if len(args) == 2 && args[0] == "profile" && args[1] == "list" {
		return adsListProfiles(c)
	}
	if len(args) == 0 || args[0] == "status" {
		adsStatus()
		adsNativeStatus(c)
		return nil
	}
	if args[0] == "check" {
		if len(args) == 1 {
			return adsInstallCheck(c, false)
		}
		if len(args) == 2 && args[1] == "--fresh" {
			return adsInstallCheck(c, true)
		}
		return errors.New("vward ads check [--fresh]")
	}
	if args[0] == "fetch" {
		if len(args) != 1 {
			return errors.New("vward ads fetch")
		}
		home := filepath.Join(filepath.Dir(configPath()), "ads")
		if home == adsHome {
			if e := retirementGuard(); e != nil {
				return e
			}
		}
		if _, e := adsLoadCustom(filepath.Join(home, "custom.rules")); e != nil {
			return e
		}
		// Validate any staged IoT file before moving retained settings.
		if _, e := adsLoadIoTRules(filepath.Join(home, "iot.rules")); e != nil {
			return e
		}
		return adsListsAt(c, home)
	}
	if args[0] == "run" {
		ps := []adsProfile{}
		labels := args[1:]
		var tier adsList
		if len(labels) >= 2 && labels[0] == "--filter" {
			var ok bool
			tier, ok = adsListByName(labels[1])
			if !ok {
				return adsFilterUsage()
			}
			labels = labels[2:]
		}
		for _, kind := range labels {
			p, ok := adsProfileByKind(kind)
			if !ok || adsContains(ps, p) {
				return errors.New("неверный список профилей ADS")
			}
			ps = append(ps, p)
		}
		if len(ps) == 0 {
			var e error
			ps, e = adsRequired(c)
			if e != nil {
				return e
			}
		}
		if !adsContains(ps, adsProfiles[0]) {
			return errors.New("профиль BASE обязателен")
		}
		if tier.Name != "" {
			return adsRunFor(c, ps, tier)
		}
		return adsRun(c, ps)
	}
	lock, e := adsCLILock()
	if e != nil {
		return e
	}
	defer lock.Close()
	if e = retirementGuard(); e != nil {
		return e
	}
	enabled := filepath.Join(adsHome, "enabled")
	switch args[0] {
	case "filter":
		return adsFilterMutation(c, args[1:])
	case "pending", "release":
		if len(args) != 1 {
			return errors.New("vward ads pending | release")
		}
		l, e := lockNativeLists(c.Runtime)
		if e != nil {
			return e
		}
		defer l.Close()
		rec, e := readCatalogPending()
		if os.IsNotExist(e) && args[0] == "pending" {
			fmt.Println("Нет незавершённых изменений ADS")
			return nil
		}
		if e != nil {
			return e
		}
		if rec.Service != "native-ads" {
			return errors.New("незавершённая операция другого компонента")
		}
		if args[0] == "pending" {
			fmt.Println("Незавершённое изменение ADS; перед освобождением проверьте настройки Keenetic.")
			return nil
		}
		if e = clearCatalogPending(); e != nil {
			return e
		}
		fmt.Println("Журнал ADS освобождён; штатные настройки и владение не изменены")
		return nil
	case "prefetch":
		if _, e := os.Stat(enabled); os.IsNotExist(e) {
			return nil
		} else if e != nil {
			return e
		}
		if _, e := adsLoadCustom(filepath.Join(adsHome, "custom.rules")); e != nil {
			return e
		}
		// Upgrade preflight: validate private optional IoT rules before
		// stopping/replacing a working installation. No runtime watcher.
		if _, e := adsLoadIoTRules(filepath.Join(adsHome, "iot.rules")); e != nil {
			return e
		}
		return adsLists(c)
	case "prepare":
		if e := adsStart(c); e != nil {
			return e
		}
		adsStatus()
		return nil
	case "test":
		return adsTest(c)
	case "on":
		duringInstall := len(args) == 2 && args[1] == "--install"
		if len(args) != 1 && !duringInstall {
			return errors.New("vward ads on")
		}
		if duringInstall {
			if e := validateInstallReceipt(c); e != nil {
				return e
			}
		}
		lines, e := adsConfig(c)
		if e != nil {
			return e
		}
		if _, _, e = adsPlanOn(lines, c.RouterDNS); e != nil {
			return e
		}
		if e := adsStart(c); e != nil {
			return e
		}
		if e := adsTest(c); e != nil {
			return e
		}
		if e := adsNativeOnMode(c, duringInstall); e != nil {
			return e
		}
		if e := os.WriteFile(enabled, []byte("1\n"), 0600); e != nil {
			return e
		}
		adsStatus()
		adsNativeStatus(c)
		return nil
	case "migrate":
		if len(args) >= 3 && args[1] == "--legacy-check" {
			return adsMigrationLegacyWith(c, false, adsHome, adsMigrationStart, args[2:], "")
		}
		if len(args) >= 4 && args[1] == "--legacy-apply" {
			return adsMigrationLegacyWith(c, true, adsHome, adsMigrationStart, args[3:], args[2])
		}
		if len(args) != 2 || (args[1] != "--check" && args[1] != "--apply") {
			return errors.New("vward ads migrate --check|--apply|--legacy-check HONOR TCL|--legacy-apply TOKEN HONOR TCL")
		}
		return adsMigration(c, args[1] == "--apply")
	case "reload":
		if _, e := os.Stat(enabled); e != nil {
			return errors.New("ADS не включён")
		}
		ps, e := adsRequired(c)
		if e != nil {
			return e
		}
		return adsStartWith(c, ps, true)
	case "resume":
		if _, e := os.Stat(enabled); e == nil {
			return adsStart(c)
		}
		return nil
	case "halt":
		// Native assignments must not be stranded by Entware stop.
		lines, e := adsConfig(c)
		if e != nil {
			return e
		}
		own, e := readADSOwnership()
		if e != nil {
			return e
		}
		cmds, e := adsRemovalPlan(lines, c.RouterDNS, own)
		if e != nil {
			return e
		}
		if len(cmds) > 0 {
			return errors.New("ADS имеет штатные зависимости; для отключения используйте ads off")
		}
		if e = adsStop(); e != nil {
			return e
		}
		return adsWaitStopped()
	case "off":
		if e := adsNativeOff(c); e != nil {
			return e
		}
		_ = os.Remove(enabled)
		return adsStop()
	case "profile":
		if len(args) == 3 && args[1] == "remove" {
			return adsProfileRemove(c, args[2])
		}
		if len(args) != 2 {
			return errors.New("vward ads profile list|" + adsProfileKinds)
		}
		return adsProfileCreate(c, args[1])
	case "device":
		if len(args) != 3 {
			return errors.New("vward ads device MAC " + adsProfileKinds)
		}
		return adsDevice(c, args[1], args[2])
	default:
		return errors.New("vward ads on|off|prepare|reload|test|status|filter|iot-rules check|migrate --check|--apply|--legacy-check LABEL...|--legacy-apply TOKEN LABEL...|profile list|KIND|device MAC " + adsProfileKinds)
	}
}

func adsDevice(c configuration, mac, kind string) error {
	m, e := net.ParseMAC(mac)
	if e != nil || len(m) != 6 {
		return errors.New("укажите MAC устройства")
	}
	mac = strings.ToLower(m.String())
	p, ok := adsProfileByKind(kind)
	if !ok {
		return errors.New("профиль " + adsProfileKinds)
	}
	lines, e := adsConfig(c)
	if e != nil {
		return e
	}
	st := adsReadState(lines)
	for _, a := range st.assignments {
		if a[2] == "host" && strings.EqualFold(a[4], mac) {
			own := false
			for _, pr := range adsProfiles {
				if a[3] == "profile" && a[5] == pr.name && adsProfileMatches(st, pr, c.RouterDNS) {
					own = true
				}
			}
			if !own {
				return errors.New("у устройства уже выбран другой DNS-профиль; он сохранён")
			}
		}
	}
	if e = adsProfileCreate(c, kind); e != nil {
		return e
	}
	lines, e = adsConfig(c)
	if e != nil {
		return e
	}
	st = adsReadState(lines)
	for _, a := range st.assignments {
		if a[2] == "host" && strings.EqualFold(a[4], mac) {
			if a[3] == "profile" && a[5] == p.name {
				return nil
			}
			own := false
			for _, pr := range adsProfiles {
				if a[3] == "profile" && a[5] == pr.name && adsProfileMatches(st, pr, c.RouterDNS) {
					own = true
				}
			}
			if !own {
				return errors.New("профиль устройства изменился; он сохранён")
			}
		}
	}
	lock, e := beginADSNative(c, false)
	if e != nil {
		return e
	}
	defer lock.Close()
	latest, e := adsConfig(c)
	if e != nil {
		return e
	}
	if !slices.Equal(lines, latest) {
		return errors.New("DNS-конфигурация изменилась; назначение отменено")
	}
	own, e := readADSOwnership()
	if e != nil {
		return e
	}
	canOwn := true
	for _, a := range st.assignments {
		if a[2] == "host" && strings.EqualFold(a[4], mac) {
			row := strings.Join(a, " ")
			at := slices.Index(own.Assignments, row)
			if at < 0 {
				canOwn = false
			} else {
				own.Assignments = append(own.Assignments[:at], own.Assignments[at+1:]...)
			}
		}
	}
	txn := nativeListTxn{origin: "native-ads"}
	if e = adsNativeCall(c, &txn, "dns-proxy filter assign host profile "+mac+" "+p.name); e != nil {
		return e
	}
	lines, e = adsConfig(c)
	if e != nil {
		return e
	}
	st = adsReadState(lines)
	for _, a := range st.assignments {
		if a[2] == "host" && a[3] == "profile" && strings.EqualFold(a[4], mac) && a[5] == p.name && adsProfileMatches(st, p, c.RouterDNS) {
			if e = adsNativeCall(c, &txn, "system configuration save"); e != nil {
				return e
			}
			row := strings.Join(a, " ")
			if canOwn && !slices.Contains(own.Assignments, row) {
				own.Assignments = append(own.Assignments, row)
			}
			if e = writeADSOwnership(own); e != nil {
				return e
			}
			return txn.finish(nil)
		}
	}
	return errors.New("назначение DNS-профиля не подтверждено")
}
func adsNativeStatus(c configuration) {
	lines, e := adsConfig(c)
	if e != nil {
		fmt.Println("Профили Keenetic: неизвестно")
		return
	}
	n := 0
	own, _ := adsTypeOwnership(lines, c.RouterDNS)
	st := adsReadState(lines)
	for _, l := range lines {
		a := strings.Fields(l)
		if len(a) >= 6 && a[0] == "filter" && a[1] == "assign" {
			for _, p := range adsProfiles {
				if a[5] == p.name && adsProfileMatches(st, p, c.RouterDNS) && (!adsNewType(p) || adsTypeOwned(lines, p, own)) {
					n++
				}
			}
		}
	}
	fmt.Printf("Назначения VWARD ADS в Keenetic: %d\n", n)
	for _, p := range adsProfiles {
		if adsNewType(p) && adsProfileMatches(st, p, c.RouterDNS) && !adsTypeOwned(lines, p, own) {
			fmt.Printf("Внимание: владение профилем %s не подтверждено; назначения сохранены.\n", p.label)
		}
	}
	if n == 0 {
		fmt.Println("Внимание: ни одному устройству или сегменту не назначен VWARD ADS. Выберите профиль в настройках Keenetic; чужие назначения сохранены.")
	}
}
func adsTest(c configuration) error {
	ps, e := adsRequired(c)
	if e != nil {
		return e
	}
	return adsTestProfiles(c, ps)
}
func adsTestProfiles(c configuration, ps []adsProfile) error {
	failed := false
	for _, p := range ps {
		cases := []struct {
			name  string
			block bool
		}{{"www.youtube.com.", false}, {"yandex.ru.", false}, {"googleads.g.doubleclick.net.", true}}
		if p.label == "HONOR" || p.label == "MOBILE" {
			cases = append(cases, struct {
				name  string
				block bool
			}{"apm.yun.hihonor.com.", true})
		}
		if p.label == "TCL" || p.label == "TV" {
			cases = append(cases, struct {
				name  string
				block bool
			}{"events.cid.samba.tv.", true})
		}
		if p.label == "SAMSUNG" {
			cases = append(cases, struct {
				name  string
				block bool
			}{"samsungads.com.", true})
		}
		if p.label == "LG" {
			cases = append(cases, struct {
				name  string
				block bool
			}{"lgsmartad.com.", true})
		}
		for _, tc := range cases {
			q := new(dns.Msg).SetQuestion(tc.name, dns.TypeA)
			r, _, e := (&dns.Client{Timeout: 8 * time.Second}).Exchange(q, net.JoinHostPort(c.RouterDNS, fmt.Sprint(p.port)))
			ok := e == nil && r != nil && (tc.block && r.Rcode == dns.RcodeNameError || !tc.block && r.Rcode == dns.RcodeSuccess && len(r.Answer) > 0)
			fmt.Printf("%s %s expected_block=%t PASS=%t\n", p.label, tc.name, tc.block, ok)
			if !ok {
				failed = true
			}
		}
	}
	if failed {
		return errors.New("не все DNS-пробы ADS прошли")
	}
	return nil
}
