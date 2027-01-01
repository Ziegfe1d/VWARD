package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

const version = "1.0.27"

type configuration struct {
	Components         string `json:"components,omitempty"`
	Subscription       string `json:"subscription"`
	Country            string `json:"country"`
	ServerPreference   string `json:"server_preference,omitempty"`
	WAN                string `json:"wan"`
	LAN                string `json:"lan"`
	RouterDNS          string `json:"router_dns"`
	Tunnel             string `json:"tunnel"`
	NativeTunnel       string `json:"native_tunnel"`
	AutoGroup          string `json:"auto_group"`
	Xray               string `json:"xray"`
	NDMC               string `json:"ndmc"`
	Runtime            string `json:"runtime"`
	Log                string `json:"log"`
	ProbePort          int    `json:"probe_port"`
	CheckSeconds       int    `json:"check_seconds"`
	DomainSeconds      int    `json:"domain_seconds"`
	HealthURL          string `json:"health_url"`
	AutoServer         bool   `json:"auto_server"`
	AutoCountry        bool   `json:"auto_country"`
	MaxHealthLatencyMS int    `json:"max_health_latency_ms"`
	HealthServices     string `json:"health_services,omitempty"`
}

func defaults() configuration {
	return configuration{Country: "FI", AutoServer: true, Tunnel: "opkgtun0", NativeTunnel: "OpkgTun0", AutoGroup: "Auto_Domains", Xray: "/opt/bin/xray", NDMC: "/bin/ndmc", Runtime: "/tmp/vward1", Log: "/opt/var/log/vward1.log", ProbePort: 17801, CheckSeconds: 30, DomainSeconds: 5, HealthURL: "https://www.gstatic.com/generate_204"}
}
func configPath() string {
	if x := os.Getenv("VWARD_CONFIG"); x != "" {
		return x
	}
	return "/opt/etc/vward-v1/config.json"
}
func loadConfig() (configuration, error) {
	c := defaults()
	b, e := readPrivateConfig(configPath())
	if e != nil {
		return c, e
	}
	if e = json.Unmarshal(b, &c); e != nil {
		return c, e
	}
	c.Country = strings.ToUpper(c.Country)
	if e = validateComponents(c); e != nil {
		return c, e
	}
	if c.hasVPN() {
		if !validServerPreference(c.ServerPreference) {
			return c, errors.New("неверное предпочтение VPN-сервера")
		}
		if e = validateFailover(c); e != nil {
			return c, e
		}
		if e = validateServiceHealthConfig(c); e != nil {
			return c, e
		}
	}
	if c.hasVPN() && (c.Subscription == "" || c.CheckSeconds < 5 || c.DomainSeconds < 1 || c.ProbePort < 1024 || c.ProbePort > 65535 || c.WAN == "" || !safeGroup(c.AutoGroup)) {
		return c, errors.New("неполная конфигурация")
	}
	return c, nil
}
func saveConfig(c configuration) error {
	b, e := json.MarshalIndent(c, "", "  ")
	if e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(configPath()), ".vward-config-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(b); e != nil {
		f.Close()
		return e
	}
	if e = f.Close(); e != nil {
		return e
	}
	return os.Rename(f.Name(), configPath())
}
func socketPath(c configuration) string { return filepath.Join(c.Runtime, "control.sock") }
func request(c configuration, command string) (string, error) {
	if e := privateRuntime(c.Runtime, false); e != nil {
		return "", e
	}
	st, e := os.Lstat(socketPath(c))
	if e != nil {
		return "", e
	}
	if st.Mode()&os.ModeSocket == 0 || !privateRuntimeOwner(st) {
		return "", errors.New("небезопасный сокет VWARD")
	}
	x, e := net.DialTimeout("unix", socketPath(c), time.Second)
	if e != nil {
		return "", e
	}
	defer x.Close()
	if u, ok := x.(*net.UnixConn); !ok || !sameRuntimePeer(u) {
		return "", errors.New("неподтверждённый процесс VWARD")
	}
	x.SetDeadline(time.Now().Add(20 * time.Second))
	fmt.Fprintln(x, command)
	s, e := bufio.NewReader(x).ReadString('\n')
	return strings.TrimSpace(s), e
}

// The stop reply is acknowledged before the daemon runs deferred cleanup.
// Wait for its actual lock release before permitting an immediate restart.
func waitStopped(c configuration, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	if e := privateRuntime(c.Runtime, false); e != nil {
		if os.IsNotExist(e) {
			return nil
		}
		return e
	}
	for {
		lock, e := runtimeFile(filepath.Join(c.Runtime, "daemon.lock"), os.O_RDONLY)
		if os.IsNotExist(e) {
			return nil
		}
		if e != nil {
			return e
		}
		e = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		lock.Close()
		if e == nil {
			return nil
		}
		if e != syscall.EWOULDBLOCK && e != syscall.EAGAIN {
			return e
		}
		if time.Now().After(deadline) {
			return errors.New("остановка VWARD не подтверждена")
		}
		time.Sleep(100 * time.Millisecond)
	}
}
func countryList(nodes []node) string {
	m := map[string]int{}
	for _, n := range nodes {
		if n.Country != "" {
			m[n.Country]++
		}
	}
	var l []string
	for k, n := range m {
		l = append(l, fmt.Sprintf("%s:%d", k, n))
	}
	sort.Strings(l)
	return strings.Join(l, " ")
}

type process struct {
	cmd  *exec.Cmd
	done chan error
}

func (p *process) stop() {
	if p.cmd == nil {
		return
	}
	select {
	case <-p.done:
	default:
		_ = p.cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-p.done:
		case <-time.After(3 * time.Second):
			_ = p.cmd.Process.Kill()
			<-p.done
		}
	}
	p.cmd = nil
}
func (p *process) launch(c configuration, n node) error {
	p.stop()
	b, e := xrayConfig(n, c.Tunnel, c.WAN, c.ProbePort)
	if e != nil {
		return e
	}
	f := filepath.Join(c.Runtime, "xray.json")
	if e = runtimeWrite(f, b); e != nil {
		return e
	}
	p.cmd = exec.Command(c.Xray, "run", "-c", f)
	// The daemon keeps its creating thread locked until all child cleanup.
	// A crashed/killed daemon cannot leave its own Xray holding TUN/probe.
	p.cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	p.cmd.Stdout = os.Stdout
	p.cmd.Stderr = os.Stderr
	if e = p.cmd.Start(); e != nil {
		p.cmd = nil
		return e
	}
	p.done = make(chan error, 1)
	go func(cmd *exec.Cmd, done chan error) { done <- cmd.Wait() }(p.cmd, p.done)
	return nil
}
func (p *process) alive() bool {
	if p.cmd == nil {
		return false
	}
	select {
	case <-p.done:
		p.cmd = nil
		return false
	default:
		return true
	}
}

type req struct {
	command string
	reply   chan string
	ack     chan struct{}
	gone    <-chan struct{}
}

func control(ctx context.Context, l net.Listener, q chan<- req) {
	for {
		c, e := l.Accept()
		if e != nil {
			return
		}
		if u, ok := c.(*net.UnixConn); ok && !sameRuntimePeer(u) {
			c.Close()
			continue
		}
		c.SetDeadline(time.Now().Add(20 * time.Second))
		reader := bufio.NewReader(c)
		line, e := reader.ReadString('\n')
		if e != nil {
			c.Close()
			continue
		}
		// One command per connection. A client that has disconnected or
		// exhausted the read deadline must not leave a queued action behind.
		gone := make(chan struct{})
		go func() { _, _ = reader.ReadByte(); close(gone) }()
		r := req{strings.TrimSpace(line), make(chan string, 1), make(chan struct{}), gone}
		select {
		case q <- r:
			select {
			case m := <-r.reply:
				fmt.Fprintln(c, m)
				close(r.ack)
			case <-ctx.Done():
			case <-gone:
			case <-time.After(19 * time.Second):
			}
		case <-ctx.Done():
		case <-gone:
		}
		c.Close()
	}
}
func run(c configuration) error {
	// Linux Pdeathsig is tied to the creating OS thread, not merely
	// the process. Keep this thread alive through deferred p.stop().
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer cancel()
	if e := privateRuntime(c.Runtime, true); e != nil {
		return e
	}
	lock, e := runtimeFile(filepath.Join(c.Runtime, "daemon.lock"), os.O_CREATE|os.O_RDWR)
	if e != nil {
		return e
	}
	defer lock.Close()
	if e = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		return errors.New("VWARD уже запущен")
	}
	if e = retirementGuard(); e != nil {
		return e
	}
	_ = os.Remove(socketPath(c))
	l, e := net.Listen("unix", socketPath(c))
	if e != nil {
		return e
	}
	defer l.Close()
	defer os.Remove(socketPath(c))
	if e = os.Chmod(socketPath(c), 0600); e != nil {
		return e
	}
	requests := make(chan req)
	go control(ctx, l, requests)
	domains := newAutoProbeQueue(128)
	domainCtx, domainCancel := context.WithCancel(ctx)
	book := newAutoSeenBook(filepath.Join(filepath.Dir(configPath()), "auto-seen.json"), time.Now())
	captureDone := make(chan struct{})
	go func() {
		defer close(captureDone)
		if e := captureDNS(domainCtx, c.LAN, net.ParseIP(c.RouterDNS), domains, func(d string) { book.observe(d, time.Now()) }); e != nil && domainCtx.Err() == nil {
			book.captureFailure()
			log.Print("Domains: ", e)
		}
	}()
	var vpnGeneration atomic.Uint64
	var ipRefresh atomic.Bool
	var nodes []node
	var catalog serverCatalog
	selection := newFailoverState(nil, c)
	serviceMonitor := newServiceHealthMonitor(c.HealthServices)
	var serviceEpoch uint64
	// Only network I/O runs off the state-owning OS thread. At most one
	// subscription/health check is pending; rotations cancel it, and its
	// generation must still match before its result can change VPN state.
	type networkResult struct {
		generation    uint64
		subscription  bool
		nodes         []node
		err           error
		ok            bool
		elapsed       time.Duration
		serviceName   string
		serviceResult serviceHealthOutcome
		serviceEpoch  uint64
	}
	results := make(chan networkResult, 1)
	var pending context.CancelFunc
	var workerDone chan struct{}
	var p process
	defer p.stop()
	healthy := false
	invalidateVPN := func() {
		vpnGeneration.Store((vpnGeneration.Load() &^ 1) + 2)
		if pending != nil {
			pending()
		}
	}
	current := "нет"
	proxy := fmt.Sprintf("http://127.0.0.1:%d", c.ProbePort)
	direct := httpClient(c.WAN, "", 5*time.Second)
	via := httpClient("", proxy, 5*time.Second)
	// Routing probes, snapshot reads and bounded cleanup never block health or CLI.
	autoConfig := c
	startAutoWorker := func() {
		workerDone = make(chan struct{})
		go func(done chan struct{}) {
			defer close(done)
			autoDomainLoop(domainCtx, autoConfig, book, domains.ch, vpnGeneration.Load, direct, via, &ipRefresh, domains.dequeued)
		}(workerDone)
	}
	defer func() {
		domainCancel()
		<-captureDone
		if workerDone != nil {
			<-workerDone
		}
		book.flush(time.Now(), true, true)
	}()
	defer func() {
		if pending != nil {
			pending()
			<-results
		}
	}()
	startNetworkCheck := func(subscription bool) {
		if pending != nil {
			return
		}
		checkCtx, stop := context.WithCancel(ctx)
		pending = stop
		generation := vpnGeneration.Load()
		link, wan, healthURL := c.Subscription, c.WAN, c.HealthURL
		serviceName, epoch := "", serviceEpoch
		if !subscription {
			serviceName = serviceMonitor.next()
		}
		go func() {
			r := networkResult{generation: generation, subscription: subscription}
			if subscription {
				r.nodes, r.err = downloadSubscription(checkCtx, link, wan)
			} else {
				started := time.Now()
				r.ok = probe(checkCtx, via, healthURL, true)
				r.elapsed = time.Since(started)
				if r.ok && serviceName != "" {
					r.serviceName, r.serviceEpoch = serviceName, epoch
					r.serviceResult = probeHealthService(checkCtx, via, serviceName)
				}
			}
			results <- r
		}()
	}
	applyCountry := func() {
		invalidateVPN()
		selection = newFailoverState(nodes, c)
		serviceMonitor.reset()
		current = "нет"
		healthy = false
		p.stop()
	}
	launch := func() {
		serviceMonitor.resetSamples()
		invalidateVPN()
		healthy = false
		n, ok := selection.current()
		if !ok {
			return
		}
		current = safeServerLabel(n)
		if e := p.launch(c, n); e != nil {
			log.Print("VPN: запуск Xray не удался: ", e)
			return
		}
		log.Printf("VPN: %s, %s", n.Country, current)
	}
	fail := func(dead bool) {
		selection.failedNode()
		if c.AutoServer || dead {
			if c.AutoServer {
				log.Printf("VPN: смена сервера %s", current)
			}
			launch()
		} else {
			// Keep the selected live process and retry the existing check
			// on the next tick; a failed check must still disable readiness.
			healthy = false
			invalidateVPN()
		}
	}
	initial := true
	startNetworkCheck(true)
	healthInterval := time.Duration(c.CheckSeconds) * time.Second
	healthTick := time.NewTicker(healthInterval)
	defer healthTick.Stop()
	healthCheck := func() {
		if pending != nil {
			return
		}
		if _, ok := selection.current(); !ok {
			startNetworkCheck(true)
			return
		}
		if !p.alive() {
			fail(true)
			return
		}
		startNetworkCheck(false)
	}
	for {
		// An exited child invalidates cached VPN readiness immediately,
		// independently of the periodic remote health check. Keep retry
		// bounded by the existing health ticker to avoid a crash loop.
		var childDone <-chan error
		if p.cmd != nil {
			childDone = p.done
		}
		select {
		case <-ctx.Done():
			return nil
		case <-childDone:
			p.cmd = nil
			healthy = false
			invalidateVPN()
		case <-healthTick.C:
			healthCheck()
		case result := <-results:
			pending()
			pending = nil
			if ctx.Err() != nil {
				return nil
			}
			if result.generation != vpnGeneration.Load() {
				// The old check may have finished at the same instant as a
				// rotation/cancel. Its success or failure belongs to the old
				// process, not the current server.
				continue
			}
			if initial {
				initial = false
				if result.err != nil {
					log.Print("VPN: ", result.err)
				}
				nodes = result.nodes
				catalog = newServerCatalog(nodes)
				startAutoWorker()
				applyCountry()
				launch()
				// Preserve the original first-check delay after initial launch.
				healthTick.Reset(healthInterval)
				continue
			}
			if result.subscription {
				if result.err == nil {
					nodes = result.nodes
					catalog = newServerCatalog(nodes)
					applyCountry()
					launch()
				}
				continue
			}
			alive := p.alive()
			if result.ok && alive {
				if selection.overLatency(result.elapsed) {
					log.Printf("VPN: HTTPS-отклик выше порога, %d мс", result.elapsed.Milliseconds())
					fail(false)
					continue
				}
				if result.serviceEpoch == serviceEpoch && serviceMonitor.record(&selection, result.serviceName, result.serviceResult) {
					log.Printf("VPN: повторные транспортные отказы HTTPS сервиса %s; смена сервера", result.serviceName)
					launch()
					continue
				}
				if selection.slow == 0 {
					selection.healthyNode()
				}
				if !healthy {
					log.Printf("VPN: доступен %s", current)
				}
				healthy = true
				vpnGeneration.Store(vpnGeneration.Load() | 1)
			} else {
				serviceMonitor.resetSamples()
				fail(!alive)
			}
		case r := <-requests:
			if ctx.Err() != nil {
				return nil
			}
			select {
			case <-r.gone:
				continue
			default:
			}
			a := strings.Fields(r.command)
			if len(a) == 0 {
				r.reply <- "Неизвестная команда"
				continue
			}
			switch a[0] {
			case "status":
				// A queued status and child exit may be selected in either
				// order. Never report healthy after a completed child wait.
				if healthy && !p.alive() {
					healthy = false
					invalidateVPN()
				}
				activeCountry := c.Country
				if n, ok := selection.current(); ok {
					activeCountry = n.Country
				}
				r.reply <- fmt.Sprintf("VWARD %s | страна=%s | сервер=%s | VPN=%t", version, activeCountry, current, healthy)
			case "ip-refresh":
				ipRefresh.Store(true)
				r.reply <- "IP refresh queued"
			case "health-services":
				if len(a) == 1 {
					r.reply <- serviceMonitor.description()
					continue
				}
				value, err := serviceHealthArgument(a[1:])
				if err != nil {
					r.reply <- "HEALTH-ERROR " + err.Error()
					continue
				}
				if value != "" && !c.AutoServer {
					r.reply <- "HEALTH-ERROR Проверка сервисов требует автоматической смены серверов"
					continue
				}
				if value != c.HealthServices {
					if err := setConfigField("health_services", value); err != nil {
						r.reply <- "HEALTH-ERROR Не удалось сохранить конфигурацию"
						continue
					}
					c.HealthServices = value
					serviceMonitor = newServiceHealthMonitor(value)
					serviceEpoch++ // discard old optional results without affecting general readiness
				}
				r.reply <- serviceMonitor.description()
			case "countries":
				if len(nodes) == 0 && pending != nil {
					r.reply <- "Подписка загружается"
					continue
				}
				r.reply <- countryList(nodes)
			case "servers":
				if len(nodes) == 0 && pending != nil {
					r.reply <- "SERVER-ERROR Подписка загружается"
					continue
				}
				code, page, e := parseServerListArgs(a[1:])
				if e == nil {
					active, _ := selection.current()
					var p serverPage
					p, e = catalog.list(code, page, active)
					if e == nil {
						r.reply <- serverListReply(p)
						continue
					}
				}
				r.reply <- "SERVER-ERROR " + e.Error()
			case "server":
				if len(nodes) == 0 && pending != nil {
					r.reply <- "SERVER-ERROR Подписка загружается"
					continue
				}
				var args []string
				if e := json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(r.command, "server"))), &args); e != nil {
					r.reply <- "SERVER-ERROR vward server НОМЕР@РЕВИЗИЯ | [СТРАНА] ИМЯ"
					continue
				}
				n, e := catalog.selectServer(args)
				if e != nil {
					r.reply <- "SERVER-ERROR " + e.Error()
					continue
				}
				preference := serverFingerprint(n)
				changedPreference := preference != c.ServerPreference || n.Country != c.Country
				if changedPreference {
					if e := setConfigVPNPreference(n.Country, preference, c.Subscription); e != nil {
						r.reply <- "SERVER-ERROR Не удалось сохранить конфигурацию"
						continue
					}
					c.Country, c.ServerPreference = n.Country, preference
				}
				if active, ok := selection.current(); !ok || serverFingerprint(active) != preference {
					applyCountry()
					launch()
				} else if changedPreference {
					// Already active (e.g. fallback). Update failure ordering
					// to the explicit preference without another restart.
					selection = newFailoverState(nodes, c)
					serviceMonitor.reset()
					serviceEpoch++
				}
				r.reply <- "Сервер: " + safeServerLabel(n)
			case "next":
				if _, ok := selection.current(); !ok && pending != nil {
					r.reply <- "Подписка загружается"
					continue
				}
				selection.manualNext()
				launch()
				r.reply <- "Сервер: " + current
			case "country":
				if len(a) != 2 {
					r.reply <- "Укажите код страны"
					continue
				}
				if len(nodes) == 0 && pending != nil {
					r.reply <- "Подписка загружается"
					continue
				}
				country := strings.ToUpper(a[1])
				if len(countryNodes(nodes, country)) == 0 {
					r.reply <- "Страна не найдена"
					continue
				}
				if country != c.Country || c.ServerPreference != "" {
					if e := setConfigCountry(country); e != nil {
						r.reply <- "Не удалось сохранить конфигурацию"
						continue
					}
					c.Country, c.ServerPreference = country, ""
					applyCountry()
					launch()
				} else if n, ok := selection.current(); !ok || n.Country != country {
					applyCountry()
					launch()
				}
				r.reply <- "Страна: " + c.Country
			case "stop":
				r.reply <- "Остановлено"
				select {
				case <-r.ack:
				case <-time.After(time.Second):
				}
				cancel()
				return nil
			default:
				r.reply <- "Неизвестная команда"
			}
		}
	}
}
func setup(mode string) error {
	if !validComponentMode(mode) {
		return errors.New("неизвестный набор компонентов")
	}
	if _, e := os.Lstat(configPath()); e == nil {
		return errors.New("config.json уже существует")
	} else if !os.IsNotExist(e) {
		return e
	}
	c := defaults()
	c.Components = mode
	if e := discoverFreshNetwork(&c); e != nil {
		return fmt.Errorf("Автоопределение сети: %w; конфигурация не создана", e)
	}
	fmt.Printf("WAN: %s | LAN: %s | DNS роутера: %s\n", c.WAN, c.LAN, c.RouterDNS)
	if c.hasVPN() {
		probe := func(ctx context.Context, n node) (time.Duration, error) {
			return setupTCPProbe(ctx, c.WAN, n)
		}
		a, e := readSetupVPN(context.Background(), bufio.NewReader(os.Stdin), os.Stdout, c.WAN, c.Country, downloadSubscription, probe)
		if e != nil {
			return e
		}
		c.Subscription, c.Country, c.ServerPreference = a.Subscription, a.Country, a.ServerPreference
		c.AutoServer, c.AutoCountry, c.MaxHealthLatencyMS = a.AutoServer, a.AutoCountry, a.MaxHealthLatencyMS
		if e := validateFailover(c); e != nil {
			return e
		}
	}
	if e := privateRuntime(filepath.Dir(configPath()), true); e != nil {
		return e
	}
	if e := saveConfig(c); e != nil {
		return e
	}
	fmt.Println("Конфигурация сохранена. Для запуска: vward start")
	return nil
}
func legacyMain() {
	if len(os.Args) < 2 || os.Args[1] == "help" {
		fmt.Println("VWARD " + version + ": setup | components | info | start | stop | status | countries | country FI | servers [FI] | server НОМЕР@РЕВИЗИЯ | next | health-services | domains | ip status/sync/release/ipv6-check | ads | tunnel check | uninstall | restore | version")
		return
	}
	cmd := os.Args[1]
	if cmd == "version" {
		fmt.Println("VWARD " + version)
		return
	}
	if cmd == "info" {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		probe := exec.CommandContext(ctx, "/bin/sh", "/opt/share/vward-v1/hardware-probe.sh", "--summary")
		probe.Stdout, probe.Stderr = os.Stdout, os.Stderr
		fmt.Println("VWARD " + version)
		if e := probe.Run(); e != nil {
			fmt.Fprintln(os.Stderr, "Не удалось получить сведения о роутере:", e)
			os.Exit(1)
		}
		return
	}
	if cmd == "reinstall" {
		if e := reinstallCLI(os.Args[2:]); e != nil {
			fmt.Fprintln(os.Stderr, e)
			os.Exit(1)
		}
		return
	}
	if cmd == "setup" {
		mode := "all"
		if len(os.Args) == 4 && os.Args[2] == "--components" {
			mode = os.Args[3]
		} else if len(os.Args) != 2 {
			fmt.Fprintln(os.Stderr, "vward setup --components all|vpn|ads")
			os.Exit(1)
		}
		if e := setup(mode); e != nil {
			fmt.Fprintln(os.Stderr, e)
			os.Exit(1)
		}
		return
	}
	c, e := loadConfig()
	if e != nil {
		fmt.Fprintln(os.Stderr, "Конфигурация:", e)
		os.Exit(1)
	}
	if cmd == "components" {
		fmt.Println(c.componentMode())
		return
	}
	if !c.hasVPN() {
		switch cmd {
		case "start", "run", "stop", "countries", "country", "servers", "server", "next", "health-services", "domains", "ip", "tunnel":
			fmt.Fprintln(os.Stderr, "VWARD VPN не установлен")
			os.Exit(1)
		case "status":
			fmt.Println("VWARD " + version + " | VPN=not-installed | ADS")
			adsStatus()
			adsNativeStatus(c)
			return
		}
	}
	if cmd == "ads" && !c.hasADS() {
		if len(os.Args) == 2 || os.Args[2] == "status" {
			fmt.Println("VWARD ADS не установлен")
			return
		}
		fmt.Fprintln(os.Stderr, "VWARD ADS не установлен")
		os.Exit(1)
	}
	switch cmd {
	case "ip":
		e = ipCategoryCLI(c, os.Args[2:])
	case "tunnel":
		e = tunnelCheckCLI(c, os.Args[2:])
	case "uninstall":
		e = retireCLI(c, os.Args[2:])
	case "restore":
		e = restoreRetired(c, os.Args[2:])
	case "ads":
		e = adsCLI(c, os.Args[2:])
	case "domains":
		e = domainsCLI(c, os.Args[2:])
	case "run":
		e = run(c)
	case "start":
		if e = retirementGuard(); e != nil {
			break
		}
		if s, r := request(c, "status"); r == nil {
			fmt.Println(s)
			return
		}
		// A busy or unreadable daemon lock is not proof of a stopped process.
		if waitStopped(c, 0) != nil {
			e = errors.New("VWARD: состояние неизвестно, управление не отвечает")
			break
		}
		if check := readTunnelCheck(c); check.conflict != "" {
			e = errors.New("Конфликт туннеля; запуск отменён: " + check.conflict)
			break
		}
		if e = os.MkdirAll(filepath.Dir(c.Log), 0755); e != nil {
			break
		}
		f, er := os.OpenFile(c.Log, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if er != nil {
			e = er
			break
		}
		defer f.Close()
		self, er := os.Executable()
		if er != nil {
			e = er
			break
		}
		p := exec.Command(self, "run")
		p.Stdout = f
		p.Stderr = f
		p.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if e = p.Start(); e == nil {
			_ = p.Process.Release()
			fmt.Println("Запуск VWARD инициирован. Состояние: vward status")
		}
	case "stop", "status", "countries", "country", "next", "health-services", "servers", "server":
		if cmd == "health-services" && len(os.Args) > 2 {
			var value string
			if value, e = serviceHealthArgument(os.Args[2:]); e != nil {
				break
			}
			if value != "" && !c.AutoServer {
				e = errors.New("проверка сервисов требует автоматической смены серверов")
				break
			}
		}
		command := strings.Join(os.Args[1:], " ")
		if cmd == "server" {
			b, _ := json.Marshal(os.Args[2:])
			command = "server " + string(b)
		}
		s, er := request(c, command)
		if er != nil {
			if (cmd == "status" || cmd == "stop") && waitStopped(c, 0) == nil {
				fmt.Println("VWARD не запущен")
				return
			}
			if cmd == "status" {
				e = errors.New("VWARD: состояние неизвестно, управление не отвечает")
			} else {
				e = er
			}
		} else {
			if cmd == "stop" {
				e = waitStopped(c, 6*time.Second)
				if e != nil {
					break
				}
			}
			if cmd == "health-services" {
				s, e = serviceHealthCLIResult(s)
				if e != nil {
					break
				}
			}
			if cmd == "servers" || cmd == "server" {
				s, e = serverCLIResult(s)
				if e != nil {
					break
				}
			}
			fmt.Println(s)
		}
	default:
		e = errors.New("неизвестная команда")
	}
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
