package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
)

// Empty Components is the released 1.0.x configuration format: it
// contains the VPN and is capable of ADS, whose independent enabled marker
// remains authoritative. Never rewrite a legacy selection merely on read.
func (c configuration) componentMode() string {
	if c.Components == "" {
		return "all"
	}
	return c.Components
}
func (c configuration) hasVPN() bool      { return c.componentMode() == "vpn" || c.componentMode() == "all" }
func (c configuration) hasADS() bool      { return c.componentMode() == "ads" || c.componentMode() == "all" }
func validComponentMode(mode string) bool { return mode == "all" || mode == "vpn" || mode == "ads" }
func validateComponents(c configuration) error {
	if !validComponentMode(c.componentMode()) {
		return errors.New("неизвестный набор компонентов")
	}
	if c.LAN == "" {
		return errors.New("неполная конфигурация")
	}
	a, e := netip.ParseAddr(c.RouterDNS)
	if e != nil || (c.Components != "" && (!a.Is4() || a.IsLoopback() || a.IsUnspecified())) {
		return errors.New("неполная конфигурация")
	}
	return nil
}

func validateInstallReceipt(c configuration) error {
	p := filepath.Join(filepath.Dir(configPath()), "install.pending")
	fi, e := os.Lstat(p)
	if e != nil || !fi.Mode().IsRegular() || fi.Size() > 128 {
		return errors.New("журнал установки не подтверждён")
	}
	b, e := os.ReadFile(p)
	if e != nil {
		return e
	}
	f := strings.Fields(string(b))
	if len(f) != 2 || f[0] != c.componentMode() || !c.hasADS() {
		return errors.New("набор компонентов не подтверждён")
	}
	cfg, e := os.ReadFile(configPath())
	if e != nil {
		return e
	}
	if fmt.Sprintf("%x", sha256.Sum256(cfg)) != f[1] {
		return errors.New("конфигурация изменилась после подготовки")
	}
	return nil
}

// A selected retirement changes only the mode; preserve unknown future
// config fields and private subscription data in the existing file.
func setComponentMode(mode string) error {
	if !validComponentMode(mode) {
		return errors.New("неизвестный набор компонентов")
	}
	return setConfigField("components", mode)
}
func setConfigCountry(country string) error {
	return setConfigVPNPreference(country, "")
}
func setConfigVPNPreference(country, preference string, expectedSubscription ...string) error {
	if !validServerCountry(country) || !validServerPreference(preference) {
		return errors.New("неверная страна или сервер")
	}
	return setConfigFields(map[string]string{"country": country, "server_preference": preference}, expectedSubscription...)
}
func setConfigField(key, value string) error {
	return setConfigFields(map[string]string{key: value})
}
func setConfigFields(updates map[string]string, expectedSubscription ...string) error {
	p := configPath()
	lock, e := retirementLock(filepath.Join(filepath.Dir(p), "config.lock"))
	if e != nil {
		return e
	}
	defer lock.Close()
	st, e := os.Lstat(p)
	if e != nil || !st.Mode().IsRegular() {
		return errors.New("конфигурация не подтверждена")
	}
	b, e := readPrivateConfig(p)
	if e != nil {
		return e
	}
	var fields map[string]json.RawMessage
	if e = json.Unmarshal(b, &fields); e != nil || fields == nil {
		return errors.New("конфигурация не подтверждена")
	}
	if len(expectedSubscription) == 1 {
		var link string
		if json.Unmarshal(fields["subscription"], &link) != nil || link != expectedSubscription[0] {
			return errors.New("подписка изменилась; перезапустите VWARD")
		}
	}
	for key, value := range updates {
		fields[key], _ = json.Marshal(value)
	}
	out, e := json.MarshalIndent(fields, "", "  ")
	if e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(p), ".vward-mode-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, e = f.Write(out)
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e == nil {
		e = ce
	}
	if e != nil {
		return e
	}
	current, e := readPrivateConfig(p)
	if e != nil || !bytes.Equal(b, current) {
		return errors.New("конфигурация изменилась; прекращено")
	}
	if e = os.Rename(f.Name(), p); e != nil {
		return e
	}
	return syncPendingDir(p)
}
