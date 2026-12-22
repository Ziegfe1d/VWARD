package filtercmd

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// The daemon only accepts control requests through a private, local directory
// explicitly supplied by its operator. It never trusts a PID or kills a process.
func privateControlPath(path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || filepath.Base(path) == "." {
		return errors.New("control socket must be an absolute, clean path")
	}
	info, err := os.Lstat(filepath.Dir(path))
	if err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != uint32(os.Geteuid()) || !info.IsDir() || info.Mode().Perm() != 0700 {
		return errors.New("control directory must be owned by the caller and mode 0700")
	}
	return nil
}

func listenControl(path string) (*net.UnixListener, error) {
	if err := privateControlPath(path); err != nil {
		return nil, err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err = os.Chmod(path, 0600); err != nil {
		_ = listener.Close()
		return nil, err
	}
	return listener, nil
}

func controlLoop(l *net.UnixListener, stop context.CancelFunc) {
	for {
		c, e := l.AcceptUnix()
		if e != nil {
			return
		}
		_ = c.SetDeadline(time.Now().Add(time.Second))
		cmd, err := bufio.NewReader(io.LimitReader(c, 16)).ReadString('\n')
		shutdown := err == nil && cmd == "stop\n"
		if err == nil && cmd == "status\n" {
			_, _ = io.WriteString(c, "listener=ready upstream=not_checked\n")
		}
		if shutdown {
			_, _ = io.WriteString(c, "listener=stopping\n")
		}
		_ = c.Close()
		if shutdown {
			stop()
			return
		}
	}
}

func sendControl(path, op string) (string, error) {
	if err := privateControlPath(path); err != nil {
		return "", err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != uint32(os.Geteuid()) || info.Mode()&os.ModeSocket == 0 || info.Mode().Perm() != 0600 {
		return "", errors.New("not an owned control socket")
	}
	c, err := net.DialTimeout("unix", path, time.Second)
	if err != nil {
		return "", err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err = io.WriteString(c, op+"\n"); err != nil {
		return "", err
	}
	result, err := bufio.NewReader(io.LimitReader(c, 80)).ReadString('\n')
	if err != nil {
		return "", err
	}
	if (op == "status" && result != "listener=ready upstream=not_checked\n") ||
		(op == "stop" && result != "listener=stopping\n") {
		return "", errors.New("unexpected control response")
	}
	return result, nil
}

func runControl(args []string) error {
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	path := fs.String("control", "", "private local Unix socket")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 || *path == "" {
		return errors.New("requires -control and no extra arguments")
	}
	result, err := sendControl(*path, args[0])
	if err == nil {
		fmt.Print(result)
	}
	return err
}
