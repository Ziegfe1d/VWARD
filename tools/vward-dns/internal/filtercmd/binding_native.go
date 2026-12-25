package filtercmd

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/miekg/dns"
)

const maxBindingRead = 1 << 20

type boundedBuffer struct{ bytes.Buffer }

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if len(p) > maxBindingRead-b.Len() {
		return 0, errors.New("native DNS snapshot exceeds bound")
	}
	return b.Buffer.Write(p)
}

type keeneticBackend struct{}

var errBindingFrameUnverified = errors.New("native DNS running/startup framing is unverified")

func (keeneticBackend) command(ctx context.Context, args string) (string, error) {
	c, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var out boundedBuffer
	cmd := exec.CommandContext(c, "ndmc", "-c", args)
	cmd.Stdout = &out
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		return "", err
	}
	result := out.String()
	for _, line := range strings.Split(result, "\n") {
		lower := strings.ToLower(strings.TrimSpace(line))
		if strings.Contains(lower, "error") || strings.Contains(lower, "unknown command") || strings.Contains(lower, "not found") {
			return "", errors.New("Keenetic command returned an error")
		}
	}
	return result, nil
}

func overlapsDomain(a, b string) bool {
	a = hostname(strings.TrimPrefix(strings.Trim(a, "\"'"), "*."))
	return a == b || strings.HasSuffix(a, "."+b) || strings.HasSuffix(b, "."+a)
}

// A row can be classified structurally, but rc=0 and a familiar prefix do
// not attest the complete running or flash image on the supported firmware.
// A visible foreign conflict remains a veto even in a partial observation.
func configuredState(raw string, b filterBinding) (ruleState, error) {
	state, err := classifyConfiguredScope(raw, b)
	if err != nil || state == foreignRule {
		return state, err
	}
	return missingRule, errBindingFrameUnverified
}

func classifyConfiguredScope(raw string, b filterBinding) (ruleState, error) {
	seenIface, seenSep := false, false
	exact := 0
	for _, line := range strings.Split(raw, "\n") {
		fs := strings.Fields(line)
		if len(fs) == 0 {
			continue
		}
		if fs[0] == "interface" && len(fs) > 1 {
			seenIface = true
		}
		if fs[0] == "!" {
			seenSep = true
		}
		if strings.Join(fs, " ") == b.rule() {
			exact++
			continue
		}
		for _, v := range fs {
			if overlapsDomain(v, b.Domain) {
				return foreignRule, nil
			}
		}
	}
	if !seenIface || !seenSep {
		return missingRule, errors.New("incomplete router configuration")
	}
	if exact > 1 {
		return foreignRule, nil
	}
	if exact == 1 {
		return ownedRule, nil
	}
	return missingRule, nil
}

func liveState(raw string, b filterBinding) (ruleState, error) {
	foundDefault := false
	exact := 0
	for _, line := range strings.Split(raw, "\n") {
		fs := strings.Fields(line)
		if len(fs) < 3 || fs[0] != "dns_server" || fs[1] != "=" {
			continue
		}
		if len(fs) == 3 || fs[3] == "." {
			endpoint := strings.Trim(fs[2], "[]")
			if strings.HasPrefix(endpoint, "127.") || strings.HasPrefix(endpoint, "::1") {
				return foreignRule, nil
			}
			if ip, e := netip.ParseAddr(endpoint); e == nil && ip.IsGlobalUnicast() {
				foundDefault = true
			}
			if ep, e := netip.ParseAddrPort(fs[2]); e == nil && ep.Addr().IsGlobalUnicast() && !ep.Addr().IsLoopback() {
				foundDefault = true
			}
			continue
		}
		if !overlapsDomain(fs[3], b.Domain) {
			continue
		}
		if len(fs) == 4 && fs[3] == b.Domain && fs[2] == b.Endpoint.String() {
			exact++
			continue
		}
		return foreignRule, nil
	}
	if !foundDefault {
		return missingRule, errors.New("default effective DNS not proven")
	}
	if exact > 1 {
		return foreignRule, nil
	}
	if exact == 1 {
		return ownedRule, nil
	}
	return missingRule, nil
}

func readEffective() (string, error) {
	for _, path := range []string{"/var/ndnproxymain.conf", "/tmp/ndnproxymain.conf"} {
		f, err := os.Open(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		data, err := io.ReadAll(io.LimitReader(f, maxBindingRead+1))
		_ = f.Close()
		if err != nil {
			return "", err
		}
		if len(data) > maxBindingRead {
			return "", errors.New("effective DNS snapshot exceeds bound")
		}
		return string(data), nil
	}
	return "", errors.New("live DNS state unavailable")
}

func (d keeneticBackend) observe(ctx context.Context, b filterBinding) (v bindingViews, err error) {
	r, err := d.command(ctx, "show running-config")
	if err != nil {
		return v, err
	}
	if v.running, err = configuredState(r, b); err != nil {
		return v, err
	}
	l, err := readEffective()
	if err != nil {
		return v, err
	}
	if v.live, err = liveState(l, b); err != nil {
		return v, err
	}
	s, err := d.command(ctx, "more flash:startup-config")
	if err != nil {
		return v, err
	}
	v.startup, err = configuredState(s, b)
	return v, err
}

func (keeneticBackend) set(context.Context, filterBinding, bool) error {
	// Do not turn partial readback into a native write, even if a future
	// caller fails to check observe(). The stand transaction uses its
	// separate test-only backend; there is no production override.
	return errBindingFrameUnverified
}
func (keeneticBackend) prove(ctx context.Context, b filterBinding, viaFirmware bool) error {
	ep := b.Endpoint.String()
	if viaFirmware {
		ep = "127.0.0.1:53"
	}
	for _, transport := range []string{"udp", "tcp"} {
		c := &dns.Client{Net: transport, Timeout: 2 * time.Second}
		q := new(dns.Msg).SetQuestion(dns.Fqdn(b.Domain), dns.TypeA)
		a, _, err := c.ExchangeContext(ctx, q, ep)
		if err != nil || a == nil || a.Rcode != dns.RcodeSuccess || len(a.Answer) != 1 {
			return errors.New("unique DNS proof unavailable")
		}
		got, ok := a.Answer[0].(*dns.A)
		ip, valid := netip.AddrFromSlice(nil)
		if ok {
			ip, valid = netip.AddrFromSlice(got.A)
		}
		if !valid || hostname(got.Hdr.Name) != b.Domain || ip.Unmap() != b.Proof {
			return errors.New("different DNS proof")
		}
	}
	return nil
}

type diskBindingJournal struct{ file string }

func (j diskBindingJournal) remember(b filterBinding) error {
	f, err := os.OpenFile(j.file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	writeErr := json.NewEncoder(f).Encode(b)
	syncErr := f.Sync()
	closeErr := f.Close()
	// A partial journal blocks future writes rather than inventing ownership.
	return errors.Join(writeErr, syncErr, closeErr, syncBindingDir(j.file))
}
func syncBindingDir(file string) error {
	d, err := os.Open(filepath.Dir(file))
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
func (j diskBindingJournal) clear() error {
	if err := os.Remove(j.file); err != nil {
		return err
	}
	return syncBindingDir(j.file)
}
func (j diskBindingJournal) restoreRead() (filterBinding, error) {
	var b filterBinding
	info, err := os.Lstat(j.file)
	if err != nil {
		return b, err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != uint32(os.Geteuid()) || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() > 2048 {
		return b, errors.New("unsafe recovery journal")
	}
	f, err := os.Open(j.file)
	if err != nil {
		return b, err
	}
	defer f.Close()
	dec := json.NewDecoder(bufio.NewReader(io.LimitReader(f, 2049)))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&b); err != nil {
		return b, err
	}
	var extra any
	if err = dec.Decode(&extra); err != io.EOF {
		return b, errors.New("unexpected recovery data")
	}
	return b, b.validate()
}

func runBinding(args []string) error {
	if os.Getenv("VWARD_FILTER_TRIAL_LOCK") != "held-by-filter-binding-wrapper" {
		return errors.New("use the admitted binding wrapper")
	}
	return runAdmittedBinding(args)
}

func runAdmittedBinding(args []string) error {
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	state := fs.String("state", "", "explicit private recovery directory")
	domain := fs.String("domain", "", "unique reserved trial domain")
	endpoint := fs.String("endpoint", "", "explicit loopback filter endpoint")
	proof := fs.String("proof", "", "expected unique benchmark IPv4 answer")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 || *state == "" || !filepath.IsAbs(*state) {
		return errors.New("invalid arguments")
	}
	journal := diskBindingJournal{file: filepath.Join(*state, "native-binding-trial.json")}
	if err := privateControlPath(journal.file); err != nil {
		return err
	}
	if args[0] == "binding-restore" {
		if *domain != "" || *endpoint != "" || *proof != "" {
			return errors.New("restore uses stored record only")
		}
		_, err := journal.restoreRead()
		if errors.Is(err, os.ErrNotExist) {
			fmt.Println("state=off")
			return nil
		}
		if err != nil {
			return err
		}
		// An existing recovery record must be retained until native scope
		// and the independent saved image are actually established.
		return errBindingFrameUnverified
	}
	ep, err := netip.ParseAddrPort(*endpoint)
	if err != nil {
		return err
	}
	ip, err := netip.ParseAddr(*proof)
	if err != nil {
		return err
	}
	b := filterBinding{Domain: *domain, Endpoint: ep, Proof: ip}
	if err := b.validate(); err != nil {
		return err
	}
	// Current Viva evidence does not establish either configuration frame.
	// Return before probing DNS, contacting NDMC or creating a journal.
	return errBindingFrameUnverified
}
