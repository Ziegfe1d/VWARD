package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSetupCountrySelection(t *testing.T) {
	nodes := []node{{Country: "FI", Host: "fi.example", Port: 443}, {Country: "DE", Host: "de.example", Port: 443}, {Country: "DE", Host: "de.example", Port: 443}, {Country: "", Host: "unknown.example", Port: 443}}
	var output bytes.Buffer
	var mu sync.Mutex
	calls := map[string]int{}
	probe := func(_ context.Context, n node) (time.Duration, error) {
		mu.Lock()
		calls[n.Host]++
		mu.Unlock()
		if n.Country == "FI" {
			return 0, errors.New("fixture fail")
		}
		return 25 * time.Millisecond, nil
	}
	country, err := chooseSetupCountry(context.Background(), bufio.NewReader(strings.NewReader("99\nDE\n")), &output, nodes, "FI", probe)
	if err != nil || country != "DE" {
		t.Fatalf("country=%q err=%v", country, err)
	}
	s := output.String()
	for _, want := range []string{"DE", "FI", "25 мс", "2 серв.", "не подтверждена", "не определена"} {
		if !strings.Contains(s, want) {
			t.Fatalf("missing %q in %q", want, s)
		}
	}
	if calls["de.example"] != 1 || calls["fi.example"] != 1 || calls["unknown.example"] != 0 {
		t.Fatal(calls)
	}
	if strings.Contains(s, "de.example") || strings.Contains(s, "fi.example") {
		t.Fatal("endpoint leaked")
	}
}
func TestSetupCountryDefaultCancelAndUnknown(t *testing.T) {
	ns := []node{{Country: "SE", Host: "x", Port: 443}, {Country: "DE", Host: "y", Port: 443}}
	for _, tc := range []struct {
		input, preferred, expected string
		fail                       bool
	}{{"\n", "FI", "DE", false}, {"\n", "SE", "SE", false}, {"2\n", "FI", "SE", false}, {"0\n", "FI", "", true}, {"", "FI", "", true}} {
		var out bytes.Buffer
		v, e := chooseSetupCountry(context.Background(), bufio.NewReader(strings.NewReader(tc.input)), &out, ns, tc.preferred, nil)
		if (e != nil) != tc.fail || v != tc.expected {
			t.Fatalf("input=%q v=%q e=%v", tc.input, v, e)
		}
	}
	var out bytes.Buffer
	if _, e := chooseSetupCountry(context.Background(), bufio.NewReader(strings.NewReader("\n")), &out, []node{{Host: "unknown"}}, "FI", nil); e == nil {
		t.Fatal("unknown country selected")
	}
}
func TestSetupProbeBoundAndPublicAddresses(t *testing.T) {
	ns := make([]node, 0, 500)
	for i := 0; i < 500; i++ {
		c := "DE"
		if i%3 == 0 {
			c = "FI"
		}
		ns = append(ns, node{Country: c, Host: fmtHost(i), Port: 443})
	}
	var mu sync.Mutex
	calls, active, peak := 0, 0, 0
	f := func(ctx context.Context, n node) (time.Duration, error) {
		mu.Lock()
		calls++
		active++
		if active > peak {
			peak = active
		}
		mu.Unlock()
		time.Sleep(time.Millisecond)
		mu.Lock()
		active--
		mu.Unlock()
		return time.Millisecond, nil
	}
	var out bytes.Buffer
	if _, e := chooseSetupCountry(context.Background(), bufio.NewReader(strings.NewReader("1\n")), &out, ns, "FI", f); e != nil {
		t.Fatal(e)
	}
	if calls != 24 || peak > 4 {
		t.Fatalf("calls=%d peak=%d", calls, peak)
	}
	for _, x := range []string{"127.0.0.1", "10.0.0.1", "192.168.1.1", "100.64.0.1", "198.18.0.1", "192.0.2.1", "::1", "fc00::1", "::ffff:127.0.0.1", "fe80::1", "2001:db8::1"} {
		if setupPublicIP(netip.MustParseAddr(x)) {
			t.Fatalf("nonpublic %s", x)
		}
	}
	for _, x := range []string{"8.8.8.8", "2606:4700:4700::1111"} {
		if !setupPublicIP(netip.MustParseAddr(x)) {
			t.Fatalf("public %s", x)
		}
	}
}
func fmtHost(i int) string { return string(rune('a'+i%26)) + string(rune('a'+i/26%26)) + ".example" }

func TestSetupFailoverQuestions(t *testing.T) {
	for _, tc := range []struct {
		input           string
		server, country bool
		latency         int
		fail            bool
	}{{"\n\n\n", true, false, 0, false}, {"1\n1\n1200\n", true, true, 1200, false}, {"2\n", false, false, 0, false}, {"9\n1\n2\n99\n5001\n100\n", true, false, 100, false}, {"0\n", false, false, 0, true}, {"1\n", false, false, 0, true}} {
		var out bytes.Buffer
		v, e := askSetupFailover(bufio.NewReader(strings.NewReader(tc.input)), &out)
		if (e != nil) != tc.fail {
			t.Fatalf("input=%q err=%v", tc.input, e)
		}
		if !tc.fail && (v.AutoServer != tc.server || v.AutoCountry != tc.country || v.MaxHealthLatencyMS != tc.latency) {
			t.Fatalf("input=%q got %+v", tc.input, v)
		}
		if !tc.fail && !tc.server && strings.Contains(out.String(), "Разрешить переход") {
			t.Fatal("cross asked although disabled")
		}
	}
}

func TestSetupVPNInputsFetchOnceAndCancel(t *testing.T) {
	link := "https://fixture.invalid/private-subscription-key"
	nodes := []node{{Country: "DE", Host: "de.example", Port: 443}}
	var out bytes.Buffer
	calls := 0
	fetch := func(_ context.Context, l, w string) ([]node, error) {
		calls++
		if l != link || w != "wan0" {
			t.Fatal("wrong fetch")
		}
		return nodes, nil
	}
	a, e := readSetupVPN(context.Background(), bufio.NewReader(strings.NewReader(link+"\n1\n1\n2\n1500\n")), &out, "wan0", "FI", fetch, nil)
	if e != nil || calls != 1 || a.Subscription != link || a.Country != "DE" || !a.AutoServer || a.AutoCountry || a.MaxHealthLatencyMS != 1500 {
		t.Fatalf("answers %+v error=%v calls=%d", a, e, calls)
	}
	if strings.Contains(out.String(), link) {
		t.Fatal("private subscription leaked")
	}
	for _, input := range []string{"http://fixture.invalid/key\n", link + "\n0\n", link + "\n1\n0\n"} {
		out.Reset()
		if _, e = readSetupVPN(context.Background(), bufio.NewReader(strings.NewReader(input)), &out, "wan0", "FI", fetch, nil); e == nil {
			t.Fatalf("accepted %q", input)
		}
	}
}

func TestSetupTCPProbeRejectsLocalListener(t *testing.T) {
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	port := l.Addr().(*net.TCPAddr).Port
	if _, e = setupTCPProbe(context.Background(), "lo", node{Host: "127.0.0.1", Port: port}); e == nil {
		t.Fatal("local endpoint probed")
	}
	if e = l.(*net.TCPListener).SetDeadline(time.Now().Add(20 * time.Millisecond)); e != nil {
		t.Fatal(e)
	}
	if c, e := l.Accept(); e == nil {
		c.Close()
		t.Fatal("local listener was contacted")
	}
}

func TestSetupVPNHTTPSHelper(t *testing.T) {
	link := os.Getenv("VWARD_TEST_SETUP_LINK")
	if link == "" {
		t.Skip("subprocess TLS fixture only")
	}
	var out bytes.Buffer
	a, e := readSetupVPN(context.Background(), bufio.NewReader(strings.NewReader(link+"\nDE\n1\n1\n900\n")), &out, "", "FI", downloadSubscription, nil)
	if e != nil || a.Country != "DE" || !a.AutoServer || !a.AutoCountry || a.MaxHealthLatencyMS != 900 || a.Subscription != link {
		t.Fatal("HTTPS setup fixture failed", e)
	}
	if strings.Contains(out.String(), link) {
		t.Fatal("subscription URL leaked")
	}
	if !strings.Contains(out.String(), "DE") || !strings.Contains(out.String(), "FI") {
		t.Fatal("country list absent")
	}
}
func TestSetupVPNHTTPSFixture(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(fi + "\n" + de + "\n"))
	}))
	defer srv.Close()
	cert := filepath.Join(t.TempDir(), "cert.pem")
	if e := os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0600); e != nil {
		t.Fatal(e)
	}
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	cmd := exec.Command(exe, "-test.run=^TestSetupVPNHTTPSHelper$", "-test.v")
	cmd.Env = append(os.Environ(), "SSL_CERT_FILE="+cert, "VWARD_TEST_SETUP_LINK="+srv.URL+"/synthetic-private-key")
	if b, e := cmd.CombinedOutput(); e != nil {
		t.Fatalf("actual TLS fixture failed: %v %s", e, b)
	}
	if calls.Load() != 1 {
		t.Fatalf("subscription fetch count=%d", calls.Load())
	}
}

func TestSetupADSOnlyIgnoresIrrelevantFailoverFields(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("VWARD_CONFIG", p)
	if e := os.WriteFile(p, []byte(`{"components":"ads","lan":"br0","router_dns":"192.168.9.1","auto_server":false,"auto_country":true,"max_health_latency_ms":12}`), 0600); e != nil {
		t.Fatal(e)
	}
	c, e := loadConfig()
	if e != nil || !c.hasADS() || c.hasVPN() {
		t.Fatalf("ADS-only blocked by irrelevant VPN settings: %v", e)
	}
}
