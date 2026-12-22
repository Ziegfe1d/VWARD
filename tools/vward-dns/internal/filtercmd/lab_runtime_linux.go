//go:build linux && vward_doh_lab

package filtercmd

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
)

func labDispatch(args []string) (bool, error) {
	if len(args) == 0 {
		return false, nil
	}
	switch args[0] {
	case "lab-start":
		return true, labStart(args[1:])
	case "lab-service":
		return true, labService(args[1:], os.Stdin, os.Stdout)
	default:
		return false, nil
	}
}

func labStart(args []string) error {
	fs := flag.NewFlagSet("lab-start", flag.ContinueOnError)
	dir := fs.String("dir", "", "owned 0700 runtime directory")
	catalog := fs.String("catalog", "", "owned private saved catalog")
	inventory := fs.String("inventory", "", "owned static scope/bootstrap inventory")
	defaultDNS := fs.String("upstream", "", "separate high port loopback ordinary resolver")
	rules := fs.String("rules", "", "local filtering rules")
	port := fs.Int("port", 0, "high loopback DNS port on IPv4 and IPv6")
	if fs.Parse(args) != nil || fs.NArg() != 0 || *port < 1024 || *port > 65535 || *rules == "" || *dir == "" || *catalog == "" || !filepath.IsAbs(*catalog) || filepath.Clean(*catalog) != *catalog || *inventory == "" || strings.HasPrefix(*defaultDNS, "https:") {
		return errors.New("invalid Linux lab options")
	}
	ordinary, e := upstreamFor(*defaultDNS, "", *port)
	if e != nil {
		return e
	}
	defer ordinary.Close()
	f, e := os.Open(*rules)
	if e != nil {
		return errors.New("cannot open lab filter rules")
	}
	p, e := parseRules(f)
	_ = f.Close()
	if e != nil {
		return e
	}
	g, e := openLabGeneration(*dir, *catalog, *inventory, func(_ string, u *url.URL, ip netip.Addr) (upstream.Upstream, error) {
		return &dohUpstream{endpoint: u, client: newDoHClient(u, ip, &tls.Config{MinVersion: tls.VersionTLS12})}, nil
	})
	if e != nil {
		return e
	}
	defer g.close()
	return labServe(*dir, *port, p, ordinary, g)
}

func labServe(dir string, port int, p *policy, ordinary upstream.Upstream, g *labGeneration) error {
	srv, e := newLoopbackProxy(port, p, []upstream.Upstream{ordinary}, true, func(s *proxy.Proxy, q *proxy.DNSContext) error {
		g.active.RLock()
		defer g.active.RUnlock()
		q.CustomUpstreamConfig = g.current.selectFor(q.Req.Question[0].Name)
		return s.Resolve(q)
	})
	if e != nil {
		return e
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if e = srv.Start(ctx); e != nil {
		return e
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()
	l, e := labListenControl(filepath.Join(dir, "service.sock"))
	if e != nil {
		return e
	}
	defer l.Close()
	go labControl(l, g, stop)
	<-ctx.Done()
	return nil
}

// Called after taking the generation flock. Reclaim only a failed-connect
// socket owned by this supervisor UID; never unlink a live or unknown socket.
func labListenControl(path string) (*net.UnixListener, error) {
	old, e := os.Lstat(path)
	if e == nil {
		if old.Mode()&os.ModeSocket == 0 || old.Mode().Perm() != 0600 || old.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
			return nil, errors.New("lab socket ownership unverified")
		}
		c, e := net.DialTimeout("unix", path, time.Second)
		if e == nil {
			c.Close()
			return nil, errors.New("lab socket already active")
		}
		if !errors.Is(e, syscall.ECONNREFUSED) {
			return nil, errors.New("lab socket state unverified")
		}
		now, e := os.Lstat(path)
		if e != nil || !os.SameFile(old, now) || os.Remove(path) != nil {
			return nil, errors.New("lab socket changed")
		}
	} else if !os.IsNotExist(e) {
		return nil, errors.New("lab socket state unverified")
	}
	return listenControl(path)
}

func labControl(l *net.UnixListener, g *labGeneration, stop context.CancelFunc) {
	for {
		c, e := l.AcceptUnix()
		if e != nil {
			return
		}
		result := labFailure("invalid_request")
		_ = c.SetDeadline(time.Now().Add(12 * time.Second))
		raw, e := bufio.NewReader(io.LimitReader(c, 4097)).ReadBytes('\n')
		var command labCommand
		shutdown := false
		if e == nil && decodeLabCommand(raw, &command) {
			switch command.Op {
			case "status":
				if command == (labCommand{Op: "status"}) {
					result = g.status()
				}
			case "stop":
				if command == (labCommand{Op: "stop"}) {
					result = labReadback{OK: true, Scope: "linux_loopback_only"}
					shutdown = true
				}
			default:
				result = g.apply(command)
			}
		}
		_ = json.NewEncoder(c).Encode(result)
		_ = c.Close()
		if shutdown {
			stop()
			return
		}
	}
}

func labService(args []string, input io.Reader, output io.Writer) error {
	fs := flag.NewFlagSet("lab-service", flag.ContinueOnError)
	dir := fs.String("dir", "", "owned 0700 running lab directory")
	if fs.Parse(args) != nil || fs.NArg() != 0 || *dir == "" {
		return errors.New("invalid Linux lab control options")
	}
	path := filepath.Join(*dir, "service.sock")
	if privateControlPath(path) != nil {
		return errors.New("not an owned lab socket directory")
	}
	st, e := os.Lstat(path)
	if e != nil || st.Mode()&os.ModeSocket == 0 || st.Mode().Perm() != 0600 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return errors.New("not an owned lab socket")
	}
	raw, e := io.ReadAll(io.LimitReader(input, 4097))
	var req labCommand
	if e != nil || !decodeLabCommand(raw, &req) {
		return errors.New("invalid lab control request")
	}
	c, e := net.DialTimeout("unix", path, time.Second)
	if e != nil {
		return errors.New("lab controller unavailable")
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(12 * time.Second))
	canonical, e := json.Marshal(req)
	if e != nil {
		return errors.New("invalid lab control request")
	}
	if _, e = c.Write(append(canonical, '\n')); e != nil {
		return errors.New("lab controller unavailable")
	}
	data, e := bufio.NewReader(io.LimitReader(c, 65537)).ReadBytes('\n')
	var readback labReadback
	if e != nil || len(data) > 65536 || !labDecode(data, &readback) || (readback.OK && readback.Scope != "linux_loopback_only") {
		return errors.New("lab readback unavailable")
	}
	_, e = fmt.Fprintln(output, strings.TrimSuffix(string(data), "\n"))
	return e
}
