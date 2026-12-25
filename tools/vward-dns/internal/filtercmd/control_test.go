package filtercmd

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestControlUsesOwnedPrivateSocket(t *testing.T) {
	dir, err := os.MkdirTemp("", "vward-ctl-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "filter.sock")
	l, e := listenControl(path)
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	// A second instance must not unlink or take over the first listener.
	second, e := listenControl(path)
	if e == nil {
		second.Close()
		t.Fatal("took over live control socket")
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go controlLoop(l, stop)
	status, e := sendControl(path, "status")
	if e != nil || status != "listener=ready upstream=not_checked\n" {
		t.Fatalf("status=%q err=%v", status, e)
	}
	if _, e = sendControl(path, "stop"); e != nil {
		t.Fatal(e)
	}
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("stop not delivered")
	}
}

func TestControlPreservesForeignFiles(t *testing.T) {
	dir, err := os.MkdirTemp("", "vward-ctl-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "foreign")
	if e := os.WriteFile(path, []byte("do not remove"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := listenControl(path); e == nil {
		t.Fatal("foreign file overwritten")
	}
	if _, e := sendControl(path, "stop"); e == nil {
		t.Fatal("foreign file used as socket")
	}
	b, e := os.ReadFile(path)
	if e != nil || string(b) != "do not remove" {
		t.Fatalf("%q %v", b, e)
	}
	if e = os.Chmod(dir, 0755); e != nil {
		t.Fatal(e)
	}
	if _, e = listenControl(filepath.Join(dir, "filter.sock")); e == nil {
		t.Fatal("insecure directory accepted")
	}
}
