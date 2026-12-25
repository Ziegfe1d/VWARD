package filterpack

import (
	"crypto/rand"
	"errors"
	"fmt"
	"golang.org/x/sys/unix"
	"io"
	"strings"
)

// Intent records desired state only. It never writes to DNS, signals a process,
// assigns clients, or implicitly follows subsequently staged generations.
type Intent struct {
	Mode          string `json:"mode"`
	Revision      string `json:"revision"`
	Requested     string `json:"requested_generation"`
	Prepared      string `json:"prepared_generation"`
	State         string `json:"effective_state"`
	FirmwareWrite bool   `json:"write_authorized"`
}

func validIntent(mode, h string) bool { return mode == "on" && pin(h) || mode == "off" && h == "none" }
func storedIntent(d int) (v Intent, e error) {
	v = Intent{Mode: "off", Revision: "none", Requested: "none", Prepared: "none", State: "not_admitted"}
	f, n, e := regular(d, "SCOPED-INTENT", 200)
	if errors.Is(e, unix.ENOENT) {
		return v, nil
	}
	if e != nil {
		return v, e
	}
	defer f.Close()
	raw, e := io.ReadAll(io.LimitReader(f, 201))
	if e != nil || len(raw) != n {
		return v, errInvalid
	}
	ss := strings.Split(strings.TrimSuffix(string(raw), "\n"), " ")
	if len(ss) != 4 || ss[0] != "VWFI1" || !pin(ss[1]) || !validIntent(ss[2], ss[3]) || string(raw) != strings.Join(ss, " ")+"\n" {
		return v, errInvalid
	}
	v.Revision = ss[1]
	v.Mode = ss[2]
	v.Requested = ss[3]
	return v, nil
}
func observePrepared(d int, v *Intent) {
	if p, e := readPair(d); e == nil {
		v.Prepared = p.cur
	}
}
func ReadIntent(dir string) (Intent, error) {
	d, e := dirfd(dir)
	if e != nil {
		return Intent{}, e
	}
	defer unix.Close(d)
	if e = unix.Flock(d, unix.LOCK_SH|unix.LOCK_NB); e != nil {
		return Intent{}, e
	}
	v, e := storedIntent(d)
	if e == nil {
		observePrepared(d, &v)
	}
	return v, e
}
func checkRequested(d int, mode, h string, b Budget) error {
	if !validIntent(mode, h) {
		return errInvalid
	}
	if mode == "off" {
		return nil
	}
	p, e := readPair(d)
	if e != nil || p.cur != h {
		return errors.New("prepared generation changed")
	}
	_, e = fromDisk(d, h, b)
	return e
}
func SetIntent(dir, expected, mode, h string, b Budget) (Intent, error) {
	if expected != "none" && !pin(expected) || !validIntent(mode, h) {
		return Intent{}, errInvalid
	}
	d, e := dirfd(dir)
	if e != nil {
		return Intent{}, e
	}
	defer unix.Close(d)
	if e = unix.Flock(d, unix.LOCK_EX|unix.LOCK_NB); e != nil {
		return Intent{}, e
	}
	old, e := storedIntent(d)
	if e != nil {
		return Intent{}, e
	}
	if old.Revision != expected {
		return Intent{}, errors.New("filter intent changed")
	}
	if e = checkRequested(d, mode, h, b); e != nil {
		return Intent{}, e
	}
	if old.Mode == mode && old.Requested == h {
		observePrepared(d, &old)
		return old, nil
	}
	var nonce [32]byte
	if _, e = rand.Read(nonce[:]); e != nil {
		return Intent{}, e
	}
	rev := fmt.Sprintf("%x", nonce)
	tmp, e := writeTemp(d, []byte("VWFI1 "+rev+" "+mode+" "+h+"\n"))
	if e != nil {
		return Intent{}, e
	}
	defer unix.Unlinkat(d, tmp, 0)
	if e = unix.Renameat(d, tmp, d, "SCOPED-INTENT"); e != nil {
		return Intent{}, e
	}
	if e = unix.Fsync(d); e != nil {
		return Intent{}, errors.New("intent durability uncertain; read back")
	}
	v, e := storedIntent(d)
	if e != nil || v.Revision != rev || v.Requested != h || v.Mode != mode {
		return Intent{}, errors.New("intent readback failed")
	}
	observePrepared(d, &v)
	return v, nil
}

// Keep intent and staging stable during a short local, nonblocking pointer swap.
// This helper conveys no native authority. The caller must independently verify
// both live candidates and any adapter prerequisites before entering.
func WithIntent(dir, rev, mode, h string, b Budget, fn func() error) error {
	d, e := dirfd(dir)
	if e != nil {
		return e
	}
	defer unix.Close(d)
	if e = unix.Flock(d, unix.LOCK_SH|unix.LOCK_NB); e != nil {
		return e
	}
	v, e := storedIntent(d)
	if e != nil {
		return e
	}
	if rev != v.Revision || mode != v.Mode || h != v.Requested {
		return errors.New("stale filter intent")
	}
	if e = checkRequested(d, mode, h, b); e != nil {
		return e
	}
	return fn()
}

// UseApproved validates the current consent and exact on-disk generation once,
// then publishes the immutable index before releasing the same directory lock.
// The callback may only swap in-memory state, never issue I/O or change consent.
func UseApproved(dir, rev, h string, b Budget, publish func(*Packed) error) error {
	return useApproved(dir, rev, h, b, false, publish)
}

// ResumeStockApproved rechecks the owner-selected digest under the same lock
// as its bytes. Staging a successor is not consent to switch. Only the exact
// approved digest in CURRENT's retained pair can resume, never an arbitrary
// predecessor, an orphan, or a cache file.
func ResumeStockApproved(dir, rev, h string, b Budget, publish func(*Packed) error) error {
	return useApproved(dir, rev, h, b, true, publish)
}
func useApproved(dir, rev, h string, b Budget, retained bool, publish func(*Packed) error) error {
	if publish == nil || !pin(h) {
		return errInvalid
	}
	d, e := dirfd(dir)
	if e != nil {
		return e
	}
	defer unix.Close(d)
	if e = unix.Flock(d, unix.LOCK_SH|unix.LOCK_NB); e != nil {
		return e
	}
	v, e := storedIntent(d)
	if e != nil {
		return e
	}
	if v.Mode != "on" || v.Revision != rev || v.Requested != h {
		return errors.New("stale filter consent")
	}
	p, e := readPair(d)
	if e != nil || (p.cur != h && (!retained || p.prev != h)) {
		return errors.New("filter generation changed")
	}
	data, e := fromDisk(d, h, b)
	if e != nil {
		return e
	}
	return publish(data)
}
