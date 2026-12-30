package main

import (
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"syscall"
)

// Runtime directories are created under a trusted parent (normally sticky
// root-owned /tmp). Do not chmod, follow, or take ownership of an existing
// public/foreign runtime: a local process could have populated it already.
func privateRuntime(path string, create bool) error {
	if create {
		if err := os.MkdirAll(path, 0700); err != nil {
			return err
		}
	}
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !st.IsDir() || !runtimeOwner(st) || st.Mode().Perm()&0022 != 0 {
		return fmt.Errorf("небезопасный каталог VWARD runtime: %s", path)
	}
	return nil
}
func runtimeOwner(st os.FileInfo) bool {
	s, ok := st.Sys().(*syscall.Stat_t)
	return ok && s.Uid == uint32(os.Geteuid())
}
func privateRuntimeOwner(st os.FileInfo) bool {
	return runtimeOwner(st) && st.Mode().Perm()&0077 == 0
}

func runtimeFile(path string, flags int) (*os.File, error) {
	// Runtime has already been checked; nofollow also rejects stale symlinks,
	// and nonblock prevents a stray FIFO from hanging a CLI operation.
	f, err := os.OpenFile(path, flags|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !privateRuntimeOwner(st) {
		f.Close()
		return nil, fmt.Errorf("небезопасный файл VWARD runtime: %s", path)
	}
	return f, nil
}

func runtimeWrite(path string, b []byte) error {
	dir := filepath.Dir(path)
	if err := privateRuntime(dir, false); err != nil {
		return err
	}
	if st, err := os.Lstat(path); err == nil {
		if !st.Mode().IsRegular() || !privateRuntimeOwner(st) {
			return fmt.Errorf("небезопасный файл VWARD runtime: %s", path)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	f, err := os.CreateTemp(dir, ".runtime-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
func readRuntimePID(dir string) ([]byte, error) {
	if err := privateRuntime(dir, false); err != nil {
		return nil, err
	}
	f, err := runtimeFile(filepath.Join(dir, "pid"), os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b := make([]byte, 32)
	n, err := f.Read(b)
	if err != nil {
		return nil, err
	}
	if n == len(b) {
		return nil, fmt.Errorf("неверный PID ADS")
	}
	return b[:n], nil
}

// Linux checks the credentials of the peer at connect time, including a
// connection queued before the listener's chmod. Used only on control IPC.
func sameRuntimePeer(c *net.UnixConn) bool {
	raw, err := c.SyscallConn()
	if err != nil {
		return false
	}
	var uid uint32
	var credErr error
	err = raw.Control(func(fd uintptr) {
		cred, e := syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
		credErr = e
		if e == nil {
			uid = cred.Uid
		}
	})
	return err == nil && credErr == nil && uid == uint32(os.Geteuid())
}

// Config contains subscription credentials and controls native operations.
// Validate the real file before decoding it, not after a partial removal.
func readPrivateConfig(path string) ([]byte, error) {
	if err := privateRuntime(filepath.Dir(path), false); err != nil {
		return nil, err
	}
	f, err := runtimeFile(path, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}
