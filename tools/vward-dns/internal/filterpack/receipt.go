package filterpack

import (
	"errors"
	"golang.org/x/sys/unix"
	"os"
	"sync"
)

// Keep exactly one local DNS metrics producer per explicit, separate tmpfs
// directory. No per-query filesystem work. The descriptor contains no client data.
func HoldReceipt(dir string, raw []byte) (func(), error) {
	if len(raw) == 0 || len(raw) > 512 {
		return nil, errInvalid
	}
	d, e := dirfd(dir)
	if e != nil {
		return nil, e
	}
	fail := func(e error) (func(), error) { unix.Close(d); return nil, e }
	var st unix.Statfs_t
	if unix.Fstatfs(d, &st) != nil || st.Type != unix.TMPFS_MAGIC {
		return fail(errors.New("metrics receipt requires private tmpfs"))
	}
	if e = unix.Flock(d, unix.LOCK_EX|unix.LOCK_NB); e != nil {
		return fail(e)
	}
	if f, _, er := regular(d, "filter-receipt", 512); er == nil {
		f.Close()
	} else if !errors.Is(er, os.ErrNotExist) {
		return fail(er)
	}
	tmp, e := writeTemp(d, raw)
	if e != nil {
		return fail(e)
	}
	if e = unix.Renameat(d, tmp, d, "filter-receipt"); e != nil {
		_ = unix.Unlinkat(d, tmp, 0)
		return fail(e)
	}
	var once sync.Once
	return func() { once.Do(func() { _ = unix.Unlinkat(d, "filter-receipt", 0); _ = unix.Close(d) }) }, nil
}
