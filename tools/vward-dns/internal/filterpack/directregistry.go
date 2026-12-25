package filterpack

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"

	"golang.org/x/sys/unix"
)

const DirectRegistryFile = "DIRECT-REGISTRY"

// PublishDirectRegistry uses the same private directory lock and fsync
// contract as filter generations. The caller validates schema and append-only
// enrollment against the exact expected bytes before entry. Existing unknown,
// symlinked or mismatched files cannot be overwritten.
func PublishDirectRegistry(dir, expected string, raw []byte) (string, error) {
	if expected != "none" && !pin(expected) || len(raw) == 0 || len(raw) > 32768 {
		return "", errInvalid
	}
	d, e := dirfd(dir)
	if e != nil {
		return "", e
	}
	defer unix.Close(d)
	if e = unix.Flock(d, unix.LOCK_EX|unix.LOCK_NB); e != nil {
		return "", errors.New("direct registry busy")
	}
	read := func() ([]byte, error) {
		f, n, e := regular(d, DirectRegistryFile, 32768)
		if e != nil {
			return nil, e
		}
		defer f.Close()
		b, e := io.ReadAll(io.LimitReader(f, 32769))
		if e != nil || len(b) != n {
			return nil, errInvalid
		}
		return b, nil
	}
	old, e := read()
	if expected == "none" {
		if !errors.Is(e, unix.ENOENT) {
			return "", errors.New("direct registry already exists or is unverified")
		}
	} else if e != nil || fmt.Sprintf("%x", sha256.Sum256(old)) != expected {
		return "", errors.New("direct registry revision changed")
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(raw))
	if expected == digest && bytes.Equal(old, raw) {
		return digest, nil
	}
	temp, e := writeTemp(d, raw)
	if e != nil {
		return "", e
	}
	defer unix.Unlinkat(d, temp, 0)
	if expected == "none" {
		e = unix.Renameat2(d, temp, d, DirectRegistryFile, unix.RENAME_NOREPLACE)
	} else {
		e = unix.Renameat(d, temp, d, DirectRegistryFile)
	}
	if e != nil {
		return "", e
	}
	if e = unix.Fsync(d); e != nil {
		return "", errors.New("direct registry durability uncertain; read back before retry")
	}
	got, e := read()
	if e != nil || !bytes.Equal(got, raw) {
		return "", errors.New("direct registry readback failed")
	}
	return digest, nil
}
