package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The archive is private, retained on success, and never removed automatically.
// A crash after new active writes is a HOLD; before writes, explicit recovery
// can restore the old retired directory after an unchanged native readback.
type reinstallPaths struct {
	Home, Journal, Xray string
	Entries             []retirementEntry
}
type reinstallReceipt struct {
	Mode, Config, Xray string
	VPN, ADS, Restore  bool
	Files              map[string]string
}
type reinstallJournal struct{ Archive, Native string }

func reinstallDefault() reinstallPaths {
	return reinstallPaths{"/opt/etc/vward-v1", "/opt/etc/vward-reinstall.pending", "/opt/bin/xray", retireNames}
}
func hexDigest(s string) bool { _, e := hex.DecodeString(s); return len(s) == 64 && e == nil }
func fileDigest(path string) (string, error) {
	st, e := os.Lstat(path)
	if e != nil {
		return "", e
	}
	if !st.Mode().IsRegular() {
		return "", errors.New("неподтверждённый тип файла")
	}
	f, e := os.Open(path)
	if e != nil {
		return "", e
	}
	defer f.Close()
	h := sha256.New()
	if _, e = io.Copy(h, f); e != nil {
		return "", e
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}
func writeReinstallJSON(path string, value any) error {
	b, e := json.Marshal(value)
	if e != nil {
		return e
	}
	f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	if _, e = f.Write(b); e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	return syncRetirementDir(filepath.Dir(path))
}
func readReinstallJSON(path string, value any) error {
	st, e := os.Lstat(path)
	if e != nil {
		return e
	}
	if !st.Mode().IsRegular() || st.Mode().Perm() != 0600 || st.Size() > 32768 {
		return errors.New("неподтверждённый журнал переустановки")
	}
	b, e := os.ReadFile(path)
	if e != nil {
		return e
	}
	return json.Unmarshal(b, value)
}
func (p reinstallPaths) recordRetirement(mode string, vpn, ads bool, xray string) error {
	return p.recordRetirementMode(mode, vpn, ads, xray, true)
}
func (p reinstallPaths) recordRetirementMode(mode string, vpn, ads bool, xray string, restore bool) error {
	r := reinstallReceipt{Mode: mode, VPN: vpn, ADS: ads, Xray: xray, Restore: restore, Files: map[string]string{}}
	var e error
	r.Config, e = fileDigest(filepath.Join(p.Home, "config.json"))
	if e != nil {
		return e
	}
	for _, entry := range p.Entries {
		r.Files[entry.saved], e = fileDigest(filepath.Join(p.Home, "retired", entry.saved))
		if e != nil {
			return e
		}
	}
	return writeReinstallJSON(filepath.Join(p.Home, "reinstall-ready"), r)
}
func (p reinstallPaths) inspect() (r reinstallReceipt, e error) {
	if e = readReinstallJSON(filepath.Join(p.Home, "reinstall-ready"), &r); e != nil {
		return r, errors.New("переустановка: принадлежность завершённого удаления не подтверждена")
	}
	if !validComponentMode(r.Mode) || len(r.Files) != len(p.Entries) {
		return r, errors.New("неверный резерв")
	}
	for _, dir := range []string{p.Home, filepath.Join(p.Home, "retired")} {
		s, er := os.Lstat(dir)
		if er != nil || !s.IsDir() || s.Mode().Perm() != 0700 {
			return r, errors.New("неподтверждённый каталог резерва")
		}
	}
	marker, er := os.ReadFile(filepath.Join(p.Home, "retired", "state"))
	if er != nil || string(marker) != retireState {
		return r, errors.New("неподтверждённое удаление")
	}
	d, er := fileDigest(filepath.Join(p.Home, "config.json"))
	if er != nil || d != r.Config {
		return r, errors.New("конфигурация резерва изменилась")
	}
	for _, entry := range p.Entries {
		if _, er = os.Lstat(entry.active); !os.IsNotExist(er) {
			return r, errors.New("обнаружен активный или чужой файл")
		}
		d, er = fileDigest(filepath.Join(p.Home, "retired", entry.saved))
		if er != nil || d != r.Files[entry.saved] {
			return r, errors.New("архивный файл изменился")
		}
	}
	return r, nil
}
func (p reinstallPaths) archive(native string) (string, error) {
	if _, e := p.inspect(); e != nil {
		return "", e
	}
	a, e := os.MkdirTemp(filepath.Dir(p.Home), ".vward-reserve-")
	if e != nil {
		return "", e
	}
	archive := filepath.Join(a, "previous")
	if e = writeReinstallJSON(p.Journal, reinstallJournal{archive, native}); e != nil {
		return "", e
	}
	if e = os.Rename(p.Home, archive); e != nil {
		return "", e
	}
	if e = syncRetirementDir(a); e != nil {
		return "", e
	}
	if e = syncRetirementDir(filepath.Dir(p.Home)); e != nil {
		return "", e
	}
	return archive, nil
}
func (p reinstallPaths) journal() (j reinstallJournal, e error) {
	if e = readReinstallJSON(p.Journal, &j); e != nil {
		return j, e
	}
	if filepath.Base(j.Archive) != "previous" || filepath.Dir(filepath.Dir(j.Archive)) != filepath.Dir(p.Home) || !strings.HasPrefix(filepath.Base(filepath.Dir(j.Archive)), ".vward-reserve-") {
		return j, errors.New("неверный резерв")
	}
	return j, nil
}
func (p reinstallPaths) recover(native string) error {
	j, e := p.journal()
	if e != nil {
		return e
	}
	if j.Native != native {
		return errors.New("штатные настройки изменились; резерв сохранён")
	}
	if _, e = os.Lstat(p.Home); e == nil {
		// A crash before archive rename, or immediately after recovery rename.
		if _, er := os.Lstat(j.Archive); !os.IsNotExist(er) {
			return errors.New("новые файлы существуют; резерв сохранён")
		}
		if _, er := p.inspect(); er != nil {
			return er
		}
		if e = os.Remove(p.Journal); e != nil {
			return e
		}
		return syncRetirementDir(filepath.Dir(p.Journal))
	} else if !os.IsNotExist(e) {
		return e
	}
	old := p
	old.Home = j.Archive
	if _, e = old.inspect(); e != nil {
		return e
	}
	if e = os.Rename(j.Archive, p.Home); e != nil {
		return e
	}
	if e = syncRetirementDir(filepath.Dir(p.Home)); e != nil {
		return e
	}
	if e = os.Remove(p.Journal); e != nil {
		return e
	}
	return syncRetirementDir(filepath.Dir(p.Journal))
}
func nativeReinstallFingerprint() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	raw, e := nativeCommand(ctx, "/bin/ndmc", "show running-config")
	if e != nil {
		return "", e
	}
	if _, e = adsConfigLines(raw); e != nil {
		return "", e
	}
	if _, e = parseNativeLists(raw); e != nil {
		return "", e
	}
	s, e := retirementComparable(raw)
	if e != nil {
		return "", e
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(s))), nil
}
func reinstallCLI(args []string) error {
	lock, lockErr := os.Lstat("/opt/tmp/vward-install.lock")
	if len(args) != 1 || os.Geteuid() != 0 || lockErr != nil || !lock.IsDir() {
		return errors.New("внутренняя операция установщика")
	}
	p := reinstallDefault()
	switch args[0] {
	case "inspect":
		r, e := p.inspect()
		if e != nil {
			return e
		}
		rest := 0
		if r.Restore {
			rest = 1
		}
		v, a := 0, 0
		if r.VPN {
			v = 1
		}
		if r.ADS {
			a = 1
		}
		fmt.Printf("%s %d %d %d %s\n", r.Mode, rest, v, a, r.Xray)
		return nil
	case "validate-network":
		c, e := loadConfig()
		if e != nil {
			return errors.New("резерв конфигурации не читается")
		}
		d := c
		if e = discoverFreshNetwork(&d); e != nil {
			return e
		}
		if c.WAN != d.WAN || c.LAN != d.LAN || c.RouterDNS != d.RouterDNS {
			return errors.New("локальная сеть изменилась; выберите чистую установку")
		}
		return nil
	case "archive":
		n, e := nativeReinstallFingerprint()
		if e != nil {
			return e
		}
		a, e := p.archive(n)
		if e != nil {
			return e
		}
		fmt.Println(a)
		return nil
	case "recover":
		n, e := nativeReinstallFingerprint()
		if e != nil {
			return e
		}
		return p.recover(n)
	case "finish":
		j, e := p.journal()
		if e != nil {
			return e
		}
		if _, e = os.Stat(j.Archive); e != nil {
			return e
		}
		if _, e = os.Lstat(filepath.Join(p.Home, "install.pending")); !os.IsNotExist(e) {
			return errors.New("установка не завершена")
		}
		if _, e = fileDigest(filepath.Join(p.Home, "install-owned")); e != nil {
			return e
		}
		if e = os.Remove(p.Journal); e != nil {
			return e
		}
		return syncRetirementDir(filepath.Dir(p.Journal))
	}
	return errors.New("неизвестная операция переустановки")
}
