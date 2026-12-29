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
}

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
	var raw string
	switch p.label {
	case "HONOR":
		raw = adsHonorRules
		if b, e := os.ReadFile(filepath.Join(adsHome, "honor.rules")); e == nil {
			raw += "\n" + string(b)
		} else if !os.IsNotExist(e) {
			return nil, e
		}
	case "TCL":
		raw = adsTCLRules
	case "SAMSUNG":
		raw = adsSamsungRules
	case "LG":
		raw = adsLGRules
	}
	x, e := dnsfilter.Parse(strings.NewReader(raw))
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
	b, e := io.ReadAll(io.LimitReader(f, 65537))
	if e != nil || len(b) > 65536 {
		return nil, errors.New("некорректный размер custom.rules")
	}
	count := 0
	for _, line := range strings.Split(string(b), "\n") {
		a := strings.Fields(line)
		if len(a) == 0 || strings.HasPrefix(a[0], "#") {
			continue
		}
		count++
		if count > 512 || len(a) != 3 || a[1] != "exact" {
			return nil, errors.New("custom.rules: только до 512 точных правил")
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
	f, e := os.Open(path)
	if e != nil {
		return nil, 0, e
	}
	defer f.Close()
	h := sha256.New()
	p, n, e := adsParseDomains(io.TeeReader(f, h), l.Max, l.Min)
	if e != nil {
		return nil, 0, e
	}
	if fmt.Sprintf("%x", h.Sum(nil)) != adsBaseSHA256 {
		return nil, 0, errors.New("контрольная сумма списка не совпадает")
	}
	return p, n, nil
}
func adsDownload(c configuration, path string, l adsList) error {
	if _, _, e := adsLoadPinned(path, l); e == nil {
		return nil
	}
	f, e := os.CreateTemp(adsHome, ".list-")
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
	client := httpClient(c.WAN, "", 45*time.Second)
	// Public list URLs are HTTPS; reject non-HTTPS redirections.
	client.CheckRedirect = func(r *http.Request, prev []*http.Request) error {
		if r.URL.Scheme != "https" || len(prev) > 4 {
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
	if fmt.Sprintf("%x", digest.Sum(nil)) != adsBaseSHA256 {
		return errors.New("контрольная сумма списка не совпадает")
	}
	if e = f.Close(); e != nil {
		return e
	}
	if _, n, e := adsLoad(f.Name(), l.Max, l.Min); e != nil {
		return fmt.Errorf("%s: %w", l.Name, e)
	} else {
		fmt.Printf("VWARD ADS: %s, %d доменов\n", l.Name, n)
	}
	return os.Rename(f.Name(), path)
}
func adsLists(c configuration) error {
	if e := os.MkdirAll(adsHome, 0700); e != nil {
		return e
	}
	tier := adsBase
	fmt.Println("VWARD ADS: основной список", tier.Name)
	return adsDownload(c, filepath.Join(adsHome, tier.Name+".txt"), tier)
}
func adsRun(c configuration, profiles []adsProfile) error {
	if e := os.MkdirAll(adsRuntime, 0700); e != nil {
		return e
	}
	lock, e := os.OpenFile(filepath.Join(adsRuntime, "lock"), os.O_CREATE|os.O_RDWR, 0600)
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
	tier := adsBase
	base, num, e := adsLoadPinned(filepath.Join(adsHome, tier.Name+".txt"), tier)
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
	for _, pr := range profiles {
		extra, e := adsExtra(pr, base)
		if e != nil {
			return e
		}
		up, e := adsUpstreams()
		if e != nil {
			return e
		}
		lan, e := netip.ParseAddr(c.RouterDNS)
		if e != nil || !lan.Is4() || lan.IsLoopback() || lan.IsUnspecified() {
			return errors.New("неверный LAN DNS адрес роутера")
		}
		srv, e := newADSProxy(lan, pr.port, adsHealthTier(pr), base, extra, &adsCounters{}, up, local)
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
	if e = os.WriteFile(pidfile, []byte(strconv.Itoa(os.Getpid())), 0600); e != nil {
		return e
	}
	defer os.Remove(pidfile)
	fmt.Printf("VWARD ADS: %s %d domains (%d HONOR entries moved out), %d selected profiles\n", tier.Name, num-vendorRemoved, vendorRemoved, len(profiles))
	<-ctx.Done()
	return nil
}
func adsHealthTier(p adsProfile) string {
	return adsBase.Name + "/" + p.label + "/profile-v2/v" + version
}
func adsReady(c configuration, profiles []adsProfile, current bool) bool {
	for _, p := range profiles {
		s, e := adsCheckAt(c.RouterDNS, p.port)
		if e != nil || current && !strings.HasPrefix(s, adsHealthTier(p)+" ") {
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
	for i := 0; i < 15; i++ {
		f, e := os.OpenFile(filepath.Join(adsRuntime, "lock"), os.O_CREATE|os.O_RDWR, 0600)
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
	self, e := os.Executable()
	if e != nil {
		return e
	}
	f, e := os.OpenFile(adsLog, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	defer f.Close()
	args := []string{"ads", "run"}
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
		if adsReady(c, profiles, true) {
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
	b, e := os.ReadFile(filepath.Join(adsRuntime, "pid"))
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
	if len(args) != 3+len(profiles) || filepath.Base(args[0]) != "vward" || args[1] != "ads" || args[2] != "run" {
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
		for _, arg := range args[3:] {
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
	if (len(force) == 0 || !force[0]) && adsRuntimeSelected(profiles) && adsReady(c, profiles, true) {
		return nil
	}
	lan, e := netip.ParseAddr(c.RouterDNS)
	if e != nil || !lan.Is4() || lan.IsUnspecified() || lan.IsLoopback() {
		return errors.New("неверный LAN DNS адрес роутера")
	}
	// Parse the cached base once. A missing/invalid list is downloaded and
	// verified before disrupting the old process.
	base, _, e := adsLoadPinned(filepath.Join(adsHome, adsBase.Name+".txt"), adsBase)
	if e != nil {
		if e = adsLists(c); e != nil {
			return e
		}
		base, _, e = adsLoadPinned(filepath.Join(adsHome, adsBase.Name+".txt"), adsBase)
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
	if e = os.MkdirAll(adsRuntime, 0700); e != nil {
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
	if e = adsLaunch(c, profiles); e == nil {
		return nil
	}
	if len(old) > 0 {
		if se := adsStop(); se == nil && adsWaitStopped() == nil {
			if re := adsLaunch(c, old); re != nil {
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
	b, e := os.ReadFile(filepath.Join(adsRuntime, "pid"))
	if e != nil {
		return nil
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
		if s, e := adsCheck(p.port); e == nil {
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
func adsRequiredFrom(lines []string, lan string) ([]adsProfile, error) {
	st := adsReadState(lines)
	ps := []adsProfile{adsProfiles[0]}
	for _, p := range adsProfiles {
		if adsProfileMatches(st, p, lan) {
			if !adsContains(ps, p) {
				ps = append(ps, p)
			}
		} else if adsExisting(st, p) {
			for name, x := range st.profiles {
				if !strings.EqualFold(name, p.name) {
					continue
				}
				for _, u := range x.upstreams {
					if u == fmt.Sprintf("dns53 %s:%d", lan, p.port) {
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
				if u == fmt.Sprintf("dns53 %s:%d", lan, p.port) && name != p.name {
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
	return adsRequiredFrom(lines, c.RouterDNS)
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
	if adsExisting(st, requested) {
		if !adsProfileMatches(st, requested, routerDNS) {
			return nil, false, errors.New("имя DNS-профиля занято")
		}
	} else {
		if len(st.profiles) >= 8 {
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
func adsNativeOn(c configuration) error {
	lines, e := adsConfig(c)
	if e != nil {
		return e
	}
	cmds, own, e := adsPlanOn(lines, c.RouterDNS)
	if e != nil {
		return e
	}
	for _, cmd := range cmds {
		if e = adsNDM(c, cmd); e != nil {
			return e
		}
	}
	if own {
		if e = os.WriteFile(filepath.Join(adsHome, "engine-owned"), []byte("public\n"), 0600); e != nil {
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
	return adsNDM(c, "system configuration save")
}
func adsNativeOff(c configuration) error {
	lines, e := adsConfig(c)
	if e != nil {
		return e
	}
	st := adsReadState(lines)
	other := false
	ownedProfiles := map[string]bool{}
	for _, p := range adsProfiles {
		if adsProfileMatches(st, p, c.RouterDNS) {
			ownedProfiles[p.name] = true
		}
	}
	for name, p := range st.profiles {
		if !ownedProfiles[name] {
			other = true
			// An unrelated profile using one of our ports must not be stranded.
			for _, u := range p.upstreams {
				for _, pr := range adsProfiles {
					if u == fmt.Sprintf("dns53 %s:%d", c.RouterDNS, pr.port) {
						return errors.New("сторонний DNS-профиль использует ADS")
					}
				}
			}
		}
	}
	for _, a := range st.assignments {
		if a[3] == "profile" && ownedProfiles[a[5]] && (a[2] == "host" || a[2] == "interface") {
			if e = adsNDM(c, "dns-proxy no filter assign "+a[2]+" profile "+a[4]); e != nil {
				return e
			}
		} else {
			other = true
		}
	}
	for _, p := range adsProfiles {
		if ownedProfiles[p.name] {
			if e = adsNDM(c, "dns-proxy no filter profile "+p.name); e != nil {
				return e
			}
		}
	}
	owned := filepath.Join(adsHome, "engine-owned")
	if _, e = os.Stat(owned); e == nil && !other && st.engine == "public" {
		if e = adsNDM(c, "dns-proxy no filter engine"); e != nil {
			return e
		}
	}
	lines, e = adsConfig(c)
	if e != nil {
		return e
	}
	post := adsReadState(lines)
	for name := range ownedProfiles {
		if post.profiles[name] != nil {
			return errors.New("профиль ADS всё ещё активен")
		}
	}
	for _, a := range post.assignments {
		if ownedProfiles[a[5]] {
			return errors.New("назначение ADS всё ещё активно")
		}
	}
	if e = adsNDM(c, "system configuration save"); e != nil {
		return e
	}
	_ = os.Remove(owned)
	return nil
}
func adsProfileCreate(c configuration, kind string) error {
	p, ok := adsProfileByKind(kind)
	if !ok {
		return errors.New("профиль base|honor|tcl|samsung|lg")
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
	ps, e := adsRequiredFrom(lines, c.RouterDNS)
	if e != nil {
		return e
	}
	if !adsContains(ps, p) {
		ps = append(ps, p)
	}
	if e = adsStartWith(c, ps); e != nil {
		return e
	}
	if len(cmds) == 0 {
		return nil
	}
	for _, cmd := range cmds {
		if e = adsNDM(c, cmd); e != nil {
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
	return adsNDM(c, "system configuration save")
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
	if e = adsNDM(c, cmd); e != nil {
		return e
	}
	lines, e = adsConfig(c)
	if e != nil {
		return e
	}
	if adsExisting(adsReadState(lines), p) {
		return errors.New("удаление профиля не подтверждено")
	}
	if e = adsNDM(c, "system configuration save"); e != nil {
		return e
	}
	if _, e = os.Stat(filepath.Join(adsHome, "enabled")); e == nil {
		return adsStart(c)
	}
	return nil
}
func adsCLILock() (*os.File, error) {
	if e := os.MkdirAll(adsRuntime, 0700); e != nil {
		return nil, e
	}
	f, e := os.OpenFile(filepath.Join(adsRuntime, "cli.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return nil, e
	}
	if e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		f.Close()
		return nil, errors.New("ADS занят")
	}
	return f, nil
}
func adsCLI(c configuration, args []string) error {
	if len(args) == 0 || args[0] == "status" {
		adsStatus()
		adsNativeStatus(c)
		return nil
	}
	if args[0] == "run" {
		ps := []adsProfile{}
		for _, kind := range args[1:] {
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
	case "prefetch":
		if _, e := os.Stat(enabled); os.IsNotExist(e) {
			return nil
		} else if e != nil {
			return e
		}
		if _, e := adsLoadCustom(filepath.Join(adsHome, "custom.rules")); e != nil {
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
		if e := adsNativeOn(c); e != nil {
			return e
		}
		if e := os.WriteFile(enabled, []byte("1\n"), 0600); e != nil {
			return e
		}
		adsStatus()
		return nil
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
			return errors.New("vward ads profile base|honor|tcl|samsung|lg")
		}
		return adsProfileCreate(c, args[1])
	case "device":
		if len(args) != 3 {
			return errors.New("vward ads device MAC base|honor|tcl|samsung|lg")
		}
		return adsDevice(c, args[1], args[2])
	default:
		return errors.New("vward ads on|off|prepare|reload|test|status|profile KIND|device MAC base|honor|tcl|samsung|lg")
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
		return errors.New("профиль base|honor|tcl|samsung|lg")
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
	if e = adsNDM(c, "dns-proxy filter assign host profile "+mac+" "+p.name); e != nil {
		return e
	}
	lines, e = adsConfig(c)
	if e != nil {
		return e
	}
	st = adsReadState(lines)
	for _, a := range st.assignments {
		if a[2] == "host" && a[3] == "profile" && strings.EqualFold(a[4], mac) && a[5] == p.name && adsProfileMatches(st, p, c.RouterDNS) {
			return adsNDM(c, "system configuration save")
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
	for _, l := range lines {
		a := strings.Fields(l)
		if len(a) >= 6 && a[0] == "filter" && a[1] == "assign" {
			for _, p := range adsProfiles {
				if a[5] == p.name && adsProfileMatches(adsReadState(lines), p, c.RouterDNS) {
					n++
				}
			}
		}
	}
	fmt.Printf("Назначения VWARD ADS в Keenetic: %d\n", n)
}
func adsTest(c configuration) error {
	failed := false
	ps, e := adsRequired(c)
	if e != nil {
		return e
	}
	for _, p := range ps {
		cases := []struct {
			name  string
			block bool
		}{{"www.youtube.com.", false}, {"yandex.ru.", false}, {"googleads.g.doubleclick.net.", true}}
		if p.label == "HONOR" {
			cases = append(cases, struct {
				name  string
				block bool
			}{"apm.yun.hihonor.com.", true})
		}
		if p.label == "TCL" {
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
