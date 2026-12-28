package main

import (
	"bufio"
	"context"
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
	"strconv"
	"strings"
	"syscall"
	"time"
	"vward/internal/dnsfilter"
)

const adsHome = "/opt/etc/vward-v1/ads"
const adsRuntime = "/tmp/vward-ads"
const adsLog = "/opt/var/log/vward-ads.log"

var adsProfiles = []struct {
	name, label string
	port        int
}{{"VWARD_ADS", "BASE", 15353}, {"VWARD_ADS_HONOR", "HONOR", 15354}, {"VWARD_ADS_TCL", "TCL", 15355}}
var adsTV = adsList{"smart-tv", "https://raw.githubusercontent.com/PCTestAdmin/tv-blocklist/main/lists/domains.txt", 10000, 10}

func adsLoad(path string, max, min int) (*dnsfilter.Policy, int, error) {
	f, e := os.Open(path)
	if e != nil {
		return nil, 0, e
	}
	defer f.Close()
	return adsParseDomains(f, max, min)
}
func adsDownload(c configuration, path string, l adsList) error {
	if _, _, e := adsLoad(path, l.Max, l.Min); e == nil {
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
	n, e := io.Copy(f, io.LimitReader(res.Body, dnsfilter.MaxRuleBytes+1))
	if e != nil || n > dnsfilter.MaxRuleBytes {
		return errors.New("некорректный размер списка")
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
	if e := adsDownload(c, filepath.Join(adsHome, tier.Name+".txt"), tier); e != nil {
		return e
	}
	// HONOR combines base and the verified-listed APM endpoints.
	if e := adsDownload(c, filepath.Join(adsHome, "tcl.txt"), adsTV); e != nil {
		return e
	}
	return nil
}
func adsRun(c configuration) error {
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
	tier := adsBase
	base, num, e := adsLoad(filepath.Join(adsHome, tier.Name+".txt"), tier.Max, tier.Min)
	if e != nil {
		return e
	}
	tcl, tn, e := adsLoad(filepath.Join(adsHome, "tcl.txt"), adsTV.Max, adsTV.Min)
	if e != nil {
		return e
	}
	vendorRemoved := base.ExcludeZone("hihonor.com", "honor.com")
	tvRemoved := tcl.PruneCovered(base)
	honorInput := adsHonorRules
	if b, e := os.ReadFile(filepath.Join(adsHome, "honor.rules")); e == nil {
		honorInput += "\n" + string(b)
	}
	honor, e := dnsfilter.Parse(strings.NewReader(honorInput))
	if e != nil {
		return e
	}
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
	for i, pr := range adsProfiles {
		var extra *dnsfilter.Policy
		if i == 1 {
			extra = honor
		}
		if i == 2 {
			extra = tcl
		}
		up, e := adsUpstreams()
		if e != nil {
			return e
		}
		lan, e := netip.ParseAddr(c.RouterDNS)
		if e != nil || !lan.Is4() || lan.IsLoopback() || lan.IsUnspecified() {
			return errors.New("неверный LAN DNS адрес роутера")
		}
		srv, e := newADSProxy(lan, pr.port, tier.Name+"/"+pr.label, base, extra, &adsCounters{}, up)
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
	fmt.Printf("VWARD ADS: %s %d domains (%d HONOR entries moved out), TCL %d unique domains (%d redundant removed), HONOR APM/custom; listen router LAN + loopback, router-only peers\n", tier.Name, num-vendorRemoved, vendorRemoved, tn-tvRemoved, tvRemoved)
	<-ctx.Done()
	return nil
}
func adsAllReady(c configuration) bool {
	for _, p := range adsProfiles {
		if _, e := adsCheckAt(c.RouterDNS, p.port); e != nil {
			return false
		}
	}
	return true
}
func adsStart(c configuration) error {
	if adsAllReady(c) {
		return nil
	}
	if e := adsLists(c); e != nil {
		return e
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
	p := exec.Command(self, "ads", "run")
	p.Stdout = f
	p.Stderr = f
	p.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if e = p.Start(); e != nil {
		return e
	}
	_ = p.Process.Release()
	for n := 0; n < 15; n++ {
		if adsAllReady(c) {
			return nil
		}
		time.Sleep(time.Second)
	}
	return errors.New("ADS не запустился; проверьте журнал")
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
	var out []string
	scan := bufio.NewScanner(strings.NewReader(s))
	scan.Buffer(make([]byte, 4096), 1024*1024)
	for scan.Scan() {
		out = append(out, strings.Join(strings.Fields(scan.Text()), " "))
	}
	return out, scan.Err()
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
func adsPlanOn(lines []string, routerDNS string) (commands []string, ownEngine bool, err error) {
	ip, e := netip.ParseAddr(routerDNS)
	if e != nil || !ip.Is4() || ip.IsLoopback() || ip.IsUnspecified() {
		return nil, false, errors.New("нужен LAN DNS адрес роутера")
	}
	engine := ""
	homeAssigned := false
	existing := map[string]bool{}
	upstreams := map[string][]string{}
	for _, l := range lines {
		a := strings.Fields(l)
		if len(a) < 3 || a[0] != "filter" {
			continue
		}
		if a[1] == "engine" {
			engine = a[2]
		}
		if a[1] == "profile" {
			existing[a[2]] = true
			if adsOwned(a[2]) && len(a) >= 6 && a[4] == "upstream" {
				upstreams[a[2]] = append(upstreams[a[2]], a[3]+" "+a[5])
			}
		}
		if a[1] == "assign" && len(a) >= 6 && a[2] == "interface" && (strings.EqualFold(a[4], "Home") || strings.EqualFold(a[4], "Bridge0")) {
			homeAssigned = true
		}
	}
	if engine != "" && engine != "public" {
		return nil, false, errors.New("уже работает другой DNS-фильтр; его настройки не изменены")
	}
	missing := 0
	for _, p := range adsProfiles {
		if !existing[p.name] {
			missing++
		}
		if u := upstreams[p.name]; len(u) > 0 && (len(u) != 1 || u[0] != fmt.Sprintf("dns53 %s:%d", routerDNS, p.port)) {
			return nil, false, errors.New("имя DNS-профиля занято")
		}
	}
	if len(existing)+missing > 8 {
		return nil, false, errors.New("недостаточно свободных профилей DNS Keenetic")
	}
	for _, p := range adsProfiles {
		if !existing[p.name] {
			commands = append(commands, "dns-proxy filter profile "+p.name, "dns-proxy filter profile "+p.name+" description \"VWARD ADS "+p.label+"\"")
		}
		if len(upstreams[p.name]) == 0 {
			commands = append(commands, fmt.Sprintf("dns-proxy filter profile %s dns53 upstream %s:%d", p.name, routerDNS, p.port))
		}
	}
	if !homeAssigned {
		commands = append(commands, "dns-proxy filter assign interface profile Home VWARD_ADS")
	}
	if engine == "" {
		commands = append(commands, "dns-proxy filter engine public")
		ownEngine = true
	}
	return commands, ownEngine, nil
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
	other := false
	profiles := map[string]bool{}
	for _, l := range lines {
		a := strings.Fields(l)
		if len(a) >= 6 && a[0] == "filter" && a[1] == "assign" && (a[2] == "host" || a[2] == "interface") && a[3] == "profile" {
			if adsOwned(a[5]) {
				if e = adsNDM(c, "dns-proxy no filter assign "+a[2]+" profile "+a[4]); e != nil {
					return e
				}
			} else {
				other = true
			}
		} else if len(a) >= 6 && a[0] == "filter" && a[1] == "assign" {
			other = true
		}
		if len(a) >= 3 && a[0] == "filter" && a[1] == "profile" && adsOwned(a[2]) {
			profiles[a[2]] = true
		}
	}
	for p := range profiles {
		if e = adsNDM(c, "dns-proxy no filter profile "+p); e != nil {
			return e
		}
	}
	owned := filepath.Join(adsHome, "engine-owned")
	if _, e = os.Stat(owned); e == nil && !other {
		if e = adsNDM(c, "dns-proxy no filter engine"); e != nil {
			return e
		}
	}
	lines, e = adsConfig(c)
	if e != nil {
		return e
	}
	for _, l := range lines {
		a := strings.Fields(l)
		if len(a) >= 3 && a[0] == "filter" && a[1] == "profile" && adsOwned(a[2]) {
			return errors.New("профиль ADS всё ещё активен")
		}
		if len(a) >= 6 && a[0] == "filter" && a[1] == "assign" && adsOwned(a[5]) {
			return errors.New("назначение ADS всё ещё активно")
		}
	}
	if e = adsNDM(c, "system configuration save"); e != nil {
		return e
	}
	_ = os.Remove(owned)
	return nil
}
func adsCLI(c configuration, args []string) error {
	if len(args) == 0 || args[0] == "status" {
		adsStatus()
		adsNativeStatus(c)
		return nil
	}
	enabled := filepath.Join(adsHome, "enabled")
	switch args[0] {
	case "run":
		return adsRun(c)
	case "prepare":
		if e := adsStart(c); e != nil {
			return e
		}
		adsStatus()
		return nil
	case "test":
		return adsTest(c)
	case "on":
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
	case "device":
		if len(args) != 3 {
			return errors.New("vward ads device MAC base|honor|tcl")
		}
		return adsDevice(c, args[1], args[2])
	default:
		return errors.New("vward ads on|off|prepare|test|status|device MAC base|honor|tcl")
	}
}

func adsDevice(c configuration, mac, kind string) error {
	m, e := net.ParseMAC(mac)
	if e != nil || len(m) != 6 {
		return errors.New("укажите MAC устройства")
	}
	mac = strings.ToLower(m.String())
	profile := ""
	for _, p := range adsProfiles {
		if strings.EqualFold(kind, p.label) {
			profile = p.name
		}
	}
	if profile == "" {
		return errors.New("профиль base, honor или tcl")
	}
	if !adsAllReady(c) {
		return errors.New("включите VWARD ADS")
	}
	lines, e := adsConfig(c)
	if e != nil {
		return e
	}
	for _, l := range lines {
		a := strings.Fields(l)
		if len(a) >= 6 && a[0] == "filter" && a[1] == "assign" && a[2] == "host" && strings.EqualFold(a[4], mac) {
			if a[3] != "profile" || !adsOwned(a[5]) {
				return errors.New("у устройства уже выбран другой DNS-профиль; он сохранён")
			}
			if a[5] == profile {
				return nil
			}
		}
	}
	if e = adsNDM(c, "dns-proxy filter assign host profile "+mac+" "+profile); e != nil {
		return e
	}
	return adsNDM(c, "system configuration save")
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
		if len(a) >= 6 && a[0] == "filter" && a[1] == "assign" && adsOwned(a[5]) {
			n++
		}
	}
	fmt.Printf("Назначения VWARD ADS в Keenetic: %d\n", n)
}
func adsTest(c configuration) error {
	failed := false
	for _, p := range adsProfiles {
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
