package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Setup probes are informational TCP connect measurements only. No VPN child,
// credentials or HTTP request is sent. Limit samples, workers and total wait.
const setupProbeLimit = 24
const setupProbeWorkers = 4
const setupProbeBudget = 8 * time.Second

type setupCountryRow struct {
	code         string
	nodes        []node
	measured, ok int
	best         time.Duration
}
type setupProbeResult struct {
	code  string
	delay time.Duration
	ok    bool
}

func setupCountryRows(nodes []node) ([]setupCountryRow, int) {
	groups := map[string][]node{}
	unknown := 0
	for _, n := range nodes {
		if len(n.Country) != 2 || n.Country[0] < 'A' || n.Country[0] > 'Z' || n.Country[1] < 'A' || n.Country[1] > 'Z' {
			unknown++
			continue
		}
		groups[n.Country] = append(groups[n.Country], n)
	}
	rows := make([]setupCountryRow, 0, len(groups))
	for code, ns := range groups {
		rows = append(rows, setupCountryRow{code: code, nodes: ns})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].code < rows[j].code })
	return rows, unknown
}

func setupSamples(rows []setupCountryRow) []node {
	// Round robin gives each country an initial opportunity before trying more.
	// TCP can't distinguish multiple VLESS credentials at the same endpoint.
	seen := map[string]bool{}
	indices := make([]int, len(rows))
	out := make([]node, 0, setupProbeLimit)
	for len(out) < setupProbeLimit {
		progress := false
		for i, r := range rows {
			for indices[i] < len(r.nodes) {
				n := r.nodes[indices[i]]
				indices[i]++
				key := n.Country + "\x00" + net.JoinHostPort(strings.ToLower(n.Host), strconv.Itoa(n.Port))
				if seen[key] {
					continue
				}
				seen[key] = true
				out = append(out, n)
				progress = true
				break
			}
			if len(out) >= setupProbeLimit {
				break
			}
		}
		if !progress {
			break
		}
	}
	return out
}
func measureSetupCountries(ctx context.Context, rows []setupCountryRow, probe func(context.Context, node) (time.Duration, error)) {
	if probe == nil {
		return
	}
	jobs := setupSamples(rows)
	if len(jobs) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, setupProbeBudget)
	defer cancel()
	q := make(chan node, len(jobs))
	for _, n := range jobs {
		q <- n
	}
	close(q)
	results := make(chan setupProbeResult, len(jobs))
	var wg sync.WaitGroup
	for i := 0; i < min(setupProbeWorkers, len(jobs)); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := range q {
				if ctx.Err() != nil {
					return
				}
				d, e := probe(ctx, n)
				results <- setupProbeResult{n.Country, d, e == nil && d > 0}
			}
		}()
	}
	wg.Wait()
	close(results)
	index := map[string]int{}
	for i, r := range rows {
		index[r.code] = i
	}
	for r := range results {
		p := &rows[index[r.code]]
		p.measured++
		if r.ok {
			p.ok++
			if p.best == 0 || r.delay < p.best {
				p.best = r.delay
			}
		}
	}
}

func chooseSetupCountry(ctx context.Context, in *bufio.Reader, out io.Writer, nodes []node, preferred string, probe func(context.Context, node) (time.Duration, error)) (string, error) {
	country, _, e := chooseSetupServer(ctx, in, out, nodes, preferred, probe)
	return country, e
}

func chooseSetupServer(ctx context.Context, in *bufio.Reader, out io.Writer, nodes []node, preferred string, probe func(context.Context, node) (time.Duration, error)) (string, string, error) {
	rows, unknown := setupCountryRows(nodes)
	if len(rows) == 0 {
		return "", "", errors.New("в подписке не определена ни одна страна; конфигурация не создана")
	}
	if probe != nil {
		fmt.Fprintln(out, "Проверяем TCP-задержку выборочно (до 24 адресов, до 8 секунд)…")
		measureSetupCountries(ctx, rows, probe)
	}
	if ctx.Err() != nil {
		return "", "", ctx.Err()
	}
	def := rows[0].code
	for _, r := range rows {
		if r.code == preferred {
			def = preferred
			break
		}
	}
	fmt.Fprintln(out, "Страны из подписки (поддерживаемые профили VLESS):")
	for i, r := range rows {
		note := "не измерена"
		if r.measured > 0 {
			note = "TCP-доступность не подтверждена"
			if r.ok > 0 {
				note = fmt.Sprintf("TCP от %d мс", max(int64(1), r.best.Milliseconds()))
			}
			note += fmt.Sprintf(" (%d/%d ответили)", r.ok, r.measured)
		}
		fmt.Fprintf(out, "%d. %s — %d серв. — %s\n", i+1, r.code, len(r.nodes), note)
	}
	if unknown > 0 {
		fmt.Fprintf(out, "У %d профилей страна не определена; в выбор не включены.\n", unknown)
	}
	fmt.Fprintln(out, "TCP-замер не подтверждает работу VPN. 0 — отмена.")
	fmt.Fprintln(out, "Для выбора конкретного сервера введите код с ? (например DE?), затем код:номер.")
	for {
		fmt.Fprintf(out, "Выберите номер или код страны [%s]: ", def)
		line, e := in.ReadString('\n')
		if e != nil {
			return "", "", errors.New("настройка страны прервана")
		}
		s := strings.ToUpper(strings.TrimSpace(line))
		if s == "" {
			return def, "", nil
		}
		if s == "0" {
			return "", "", errors.New("установка отменена")
		}
		if n, e := strconv.Atoi(s); e == nil && n > 0 && n <= len(rows) {
			return rows[n-1].code, "", nil
		}
		if code, ok := strings.CutSuffix(s, "?"); ok {
			for _, r := range rows {
				if code != r.code {
					continue
				}
				for i, n := range uniqueServers(r.nodes) {
					if i >= serverPageSize {
						fmt.Fprintln(out, "Остальные серверы доступны после установки через vward servers.")
						break
					}
					fmt.Fprintf(out, "%s:%d — %s\n", code, i+1, safeServerLabel(n))
				}
			}
			continue
		}
		if code, index, ok := strings.Cut(s, ":"); ok {
			i, e := strconv.Atoi(index)
			if e == nil && i > 0 && i <= serverPageSize {
				for _, r := range rows {
					if code == r.code {
						servers := uniqueServers(r.nodes)
						if i <= len(servers) {
							return code, serverFingerprint(servers[i-1]), nil
						}
					}
				}
			}
			fmt.Fprintln(out, "Сервер не найден; запросите список через код с ?.")
			continue
		}
		for _, r := range rows {
			if s == r.code {
				return s, "", nil
			}
		}
		fmt.Fprintln(out, "Страна не найдена в подписке; выберите из списка.")
	}
}

// Do not send optional TCP probes to private/local/reserved destinations, even
// when a subscription returns such a host. Existing VPN parser stays intact.
var setupNonPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("::/96"), netip.MustParsePrefix("2001:2::/48"), netip.MustParsePrefix("2001:db8::/32"),
}

func setupPublicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
		return false
	}
	for _, p := range setupNonPublic {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}
func setupTCPProbe(ctx context.Context, wan string, n node) (time.Duration, error) {
	if wan == "" || n.Port < 1 || n.Port > 65535 {
		return 0, errors.New("путь не подтверждён")
	}
	ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	ips, e := net.DefaultResolver.LookupNetIP(ctx, "ip", n.Host)
	if e != nil {
		return 0, errors.New("адрес не разрешён")
	}
	d := net.Dialer{Timeout: 1500 * time.Millisecond, Control: func(_, _ string, c syscall.RawConn) error {
		var se error
		e := c.Control(func(fd uintptr) {
			se = syscall.SetsockoptString(int(fd), syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, wan)
		})
		if e != nil {
			return e
		}
		return se
	}}
	attempts := 0
	for _, ip := range ips {
		if !setupPublicIP(ip) {
			continue
		}
		if attempts >= 2 {
			break
		}
		attempts++
		start := time.Now()
		conn, e := d.DialContext(ctx, "tcp", net.JoinHostPort(ip.Unmap().String(), strconv.Itoa(n.Port)))
		if e == nil {
			elapsed := time.Since(start)
			conn.Close()
			return elapsed, nil
		}
		if ctx.Err() != nil {
			break
		}
	}
	return 0, errors.New("TCP-доступность не подтверждена")
}

type setupFailoverAnswers struct {
	AutoServer, AutoCountry bool
	MaxHealthLatencyMS      int
}

func setupYesNo(in *bufio.Reader, out io.Writer, question string, def bool) (bool, error) {
	suffix := "Нет"
	if def {
		suffix = "Да"
	}
	for {
		fmt.Fprintf(out, "%s [1 Да / 2 Нет, Enter=%s, 0 Отмена]: ", question, suffix)
		line, e := in.ReadString('\n')
		if e != nil {
			return false, errors.New("настройка VPN прервана")
		}
		switch strings.ToLower(strings.TrimSpace(line)) {
		case "":
			return def, nil
		case "1", "да", "yes", "y":
			return true, nil
		case "2", "нет", "no", "n":
			return false, nil
		case "0":
			return false, errors.New("установка отменена")
		}
		fmt.Fprintln(out, "Выберите 1, 2 или 0.")
	}
}
func askSetupFailover(in *bufio.Reader, out io.Writer) (setupFailoverAnswers, error) {
	var a setupFailoverAnswers
	var e error
	a.AutoServer, e = setupYesNo(in, out, "Автоматически менять сервер внутри выбранной страны при недоступности VPN?", true)
	if e != nil {
		return a, e
	}
	if !a.AutoServer {
		fmt.Fprintln(out, "Автоматическая смена страны и переключение из-за задержки выключены.")
		return a, nil
	}
	a.AutoCountry, e = setupYesNo(in, out, "Разрешить переход в другую страну после недоступности всех серверов выбранной?", false)
	if e != nil {
		return a, e
	}
	for {
		fmt.Fprint(out, "Порог задержки HTTPS через VPN (100–5000 мс, 3 проверки подряд; 0 — не учитывать) [0]: ")
		line, e := in.ReadString('\n')
		if e != nil {
			return a, errors.New("настройка VPN прервана")
		}
		s := strings.TrimSpace(line)
		if s == "" {
			return a, nil
		}
		n, e := strconv.Atoi(s)
		if e == nil && (n == 0 || n >= 100 && n <= 5000) {
			a.MaxHealthLatencyMS = n
			return a, nil
		}
		fmt.Fprintln(out, "Введите 0 или число от 100 до 5000.")
	}
}

type setupVPNAnswers struct {
	Subscription, Country, ServerPreference string
	setupFailoverAnswers
}

func readSetupVPN(ctx context.Context, in *bufio.Reader, out io.Writer, wan, preferred string, fetch func(context.Context, string, string) ([]node, error), probe func(context.Context, node) (time.Duration, error)) (setupVPNAnswers, error) {
	var a setupVPNAnswers
	fmt.Fprint(out, "VLESS-подписка (HTTPS): ")
	line, e := in.ReadString('\n')
	if e != nil {
		return a, errors.New("настройка VPN прервана")
	}
	link := strings.TrimSpace(line)
	u, e := url.Parse(link)
	if e != nil || u.Scheme != "https" || u.Hostname() == "" {
		return a, errors.New("укажите HTTPS-ссылку подписки")
	}
	fmt.Fprintln(out, "Загружаем подписку, проверяем поддерживаемые профили…")
	q, cancel := context.WithTimeout(ctx, 25*time.Second)
	nodes, e := fetch(q, link, wan)
	cancel()
	if e != nil {
		return a, fmt.Errorf("подписка: %w; конфигурация не создана", e)
	}
	a.Country, a.ServerPreference, e = chooseSetupServer(ctx, in, out, nodes, preferred, probe)
	if e != nil {
		return a, e
	}
	a.setupFailoverAnswers, e = askSetupFailover(in, out)
	if e != nil {
		return a, e
	}
	a.Subscription = link
	return a, nil
}
