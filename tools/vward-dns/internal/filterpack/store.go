package filterpack

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"golang.org/x/sys/unix"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func dirfd(dir string) (int, error) {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || dir == "/" {
		return -1, errInvalid
	}
	fd, e := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if e != nil {
		return -1, e
	}
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Uid != uint32(os.Geteuid()) || st.Mode&07777 != 0700 {
		unix.Close(fd)
		return -1, errors.New("private owned filter directory required")
	}
	return fd, nil
}
func regular(d int, name string, max int) (*os.File, int, error) {
	if name == "" || strings.ContainsAny(name, "/\x00") || name == "." || name == ".." {
		return nil, 0, errInvalid
	}
	fd, e := unix.Openat(d, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if e != nil {
		return nil, 0, e
	}
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Mode&07777 != 0600 || st.Nlink != 1 || st.Uid != uint32(os.Geteuid()) || st.Size <= 0 || st.Size > int64(max) {
		unix.Close(fd)
		return nil, 0, errors.New("invalid staged filter file")
	}
	return os.NewFile(uintptr(fd), name), int(st.Size), nil
}
func PrivateInput(dir, name string, max int) (*os.File, int, error) {
	d, e := dirfd(dir)
	if e != nil {
		return nil, 0, e
	}
	defer unix.Close(d)
	return regular(d, name, max)
}
func pin(h string) bool {
	if len(h) != 64 || h != strings.ToLower(h) {
		return false
	}
	_, e := hex.DecodeString(h)
	return e == nil
}

type pair struct{ cur, prev string }

func readPair(d int) (pair, error) {
	f, n, e := regular(d, "CURRENT", 160)
	if e != nil {
		return pair{}, e
	}
	defer f.Close()
	raw, e := io.ReadAll(io.LimitReader(f, 161))
	if e != nil || len(raw) != n {
		return pair{}, errInvalid
	}
	ss := strings.Split(strings.TrimSuffix(string(raw), "\n"), " ")
	if len(ss) != 3 || string(raw) != strings.Join(ss, " ")+"\n" || ss[0] != "VWF1" || !pin(ss[1]) || ss[2] != "none" && !pin(ss[2]) || ss[1] == ss[2] {
		return pair{}, errInvalid
	}
	return pair{ss[1], ss[2]}, nil
}
func fromDisk(d int, h string, b Budget) (*Packed, error) {
	if !pin(h) {
		return nil, errInvalid
	}
	l, e := b.limits()
	if e != nil {
		return nil, e
	}
	f, n, e := regular(d, "gen-"+h, l.bytes)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	idx, e := Read(f, n, b)
	if e != nil {
		return nil, e
	}
	if fmt.Sprintf("%x", sha256.Sum256(idx.raw)) != h {
		return nil, errInvalid
	}
	return idx, nil
}

// Keep the previous verified object available if the current object is torn.
// Unknown/malformed CURRENT is not authority to guess an active generation.
func Load(dir string, b Budget) (*Packed, string, error) {
	return loadGeneration(dir, b, "")
}

// LoadPinned loads only the named CURRENT image while holding its directory lock.
// A predecessor is not activation consent, even when it is cryptographically intact.
func LoadPinned(dir string, b Budget, digest string) (*Packed, error) {
	if !pin(digest) {
		return nil, errInvalid
	}
	p, _, e := loadGeneration(dir, b, digest)
	return p, e
}

func loadGeneration(dir string, b Budget, expected string) (*Packed, string, error) {
	d, e := dirfd(dir)
	if e != nil {
		return nil, "", e
	}
	defer unix.Close(d)
	if e = unix.Flock(d, unix.LOCK_SH|unix.LOCK_NB); e != nil {
		return nil, "", e
	}
	p, e := readPair(d)
	if e != nil {
		return nil, "", e
	}
	if expected != "" && expected != p.cur {
		return nil, "", errors.New("approved filter generation is not current")
	}
	v, e := fromDisk(d, p.cur, b)
	if e == nil {
		return v, "current", nil
	}
	if expected == "" && p.prev != "none" {
		v, e = fromDisk(d, p.prev, b)
		if e == nil {
			return v, "previous", nil
		}
	}
	return nil, "", errors.New("no usable verified filter generation")
}
func writeTemp(d int, raw []byte) (string, error) {
	var nonce [12]byte
	if _, e := rand.Read(nonce[:]); e != nil {
		return "", e
	}
	name := ".stage-" + hex.EncodeToString(nonce[:])
	fd, e := unix.Openat(d, name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if e != nil {
		return "", e
	}
	f := os.NewFile(uintptr(fd), name)
	if _, e = f.Write(raw); e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e == nil {
		e = ce
	}
	if e != nil {
		_ = unix.Unlinkat(d, name, 0)
		return "", e
	}
	return name, nil
}

// Publish uses CAS and fsync. No unknown file is replaced. CURRENT is the only
// mutable pointer. Errors after its rename explicitly require readback; retry is
// not authorized. Failed pre-commit validation leaves CURRENT unchanged.
func Publish(dir, expected string, raw []byte, b Budget) (string, error) {
	if expected != "none" && !pin(expected) {
		return "", errInvalid
	}
	if _, e := b.admit(len(raw), true); e != nil {
		return "", e
	}
	if _, e := parse(raw, b); e != nil {
		return "", e
	}
	h := fmt.Sprintf("%x", sha256.Sum256(raw))
	d, e := dirfd(dir)
	if e != nil {
		return "", e
	}
	defer unix.Close(d)
	if e = unix.Flock(d, unix.LOCK_EX|unix.LOCK_NB); e != nil {
		return "", errors.New("filter generation update busy")
	}
	old, e := readPair(d)
	if errors.Is(e, unix.ENOENT) {
		old = pair{"none", "none"}
	} else if e != nil {
		return "", e
	}
	if old.cur != expected {
		return "", errors.New("filter generation changed")
	}
	if old.cur != "none" {
		if _, e = fromDisk(d, old.cur, b); e != nil {
			return "", errors.New("current generation requires recovery; not replacing it")
		}
	}
	if h == old.cur {
		return h, nil
	}
	// Content address matches the digest. A pre-existing, unverifiable file is
	// never overwritten (including a symlink); a verified orphan can be reused.
	if _, e = fromDisk(d, h, b); e != nil {
		if !errors.Is(e, unix.ENOENT) {
			return "", e
		}
		tmp, e := writeTemp(d, raw)
		if e != nil {
			return "", e
		}
		defer unix.Unlinkat(d, tmp, 0)
		// A crash cannot leave the published object with a second staging
		// hardlink. Do not silently downgrade filesystems that lack NOREPLACE.
		if e = unix.Renameat2(d, tmp, d, "gen-"+h, unix.RENAME_NOREPLACE); e != nil {
			return "", e
		}
		if e = unix.Fsync(d); e != nil {
			return "", e
		}
	}
	if _, e = fromDisk(d, h, b); e != nil {
		return "", e
	}
	pointer := []byte("VWF1 " + h + " " + old.cur + "\n")
	tmp, e := writeTemp(d, pointer)
	if e != nil {
		return "", e
	}
	defer unix.Unlinkat(d, tmp, 0)
	if e = unix.Renameat(d, tmp, d, "CURRENT"); e != nil {
		return "", e
	}
	if e = unix.Fsync(d); e != nil {
		return "", errors.New("filter pointer durability uncertain; read back before retry")
	}
	if old.prev != "none" && old.prev != h {
		_ = unix.Unlinkat(d, "gen-"+old.prev, 0)
	}
	return h, nil
}
