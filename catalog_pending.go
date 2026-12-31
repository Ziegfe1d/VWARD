package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// The receipt is deliberately not an ownership ledger: after an ambiguous
// command, we cannot know which entries belong to VWARD vs an external writer.
// Its presence stops automated native list/route updates until review.
type catalogDomainPending struct {
	Service string
	Group   string
	Plan    []string
}

func catalogPendingPath() string {
	return filepath.Join(filepath.Dir(configPath()), "catalog-domains.pending.json")
}
func catalogPendingGuard() error {
	_, e := os.Lstat(catalogPendingPath())
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		return errors.New("состояние журнала доменных списков не подтверждено")
	}
	return errors.New("незавершённое обновление доменов; vward domains pending")
}

// A native configuration save includes IP routes as well as domains.
// Uncertain IP state therefore blocks every VWARD native-list writer.
func catalogMutationGuard(c configuration) error { return catalogMutationGuardMode(c, false) }
func catalogMutationGuardMode(c configuration, duringInstall bool) error {
	dir := filepath.Dir(configPath())
	for _, name := range []string{"router-prepare.pending", "install.pending", "upgrade.pending"} {
		if name == "install.pending" && duringInstall {
			continue
		}
		if _, e := os.Lstat(filepath.Join(dir, name)); !os.IsNotExist(e) {
			return errors.New("незавершённая установка/подготовка; штатные записи приостановлены")
		}
	}
	if e := catalogPendingGuard(); e != nil {
		return e
	}
	for _, spec := range ipCatalogSpecs {
		st, e := readCatalogIPState(ipCatalogStatePath(dir, spec.name), c.NativeTunnel, spec.name)
		if e != nil {
			return fmt.Errorf("%s: %w", spec.name, e)
		}
		if st.Pending {
			return fmt.Errorf("незавершённое изменение IP; vward ip release %s", spec.name)
		}
	}
	return nil
}

func syncPendingDir(path string) error {
	d, e := os.Open(filepath.Dir(path))
	if e != nil {
		return e
	}
	defer d.Close()
	return d.Sync()
}
func beginCatalogPending(svc, id string, plan []string) error {
	if !safeGroup(id) || len(plan) == 0 || len(plan) > 10 {
		return errors.New("неверный план обновления доменов")
	}
	return writeCatalogPending(catalogDomainPending{svc, id, plan})
}
func writeCatalogPending(receipt catalogDomainPending) error {
	path := catalogPendingPath()
	f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return fmt.Errorf("журнал доменов не создан: %w", e)
	}
	e = json.NewEncoder(f).Encode(receipt)
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e == nil {
		e = ce
	}
	if e != nil {
		return e
	} // Leave even an unreadable marker; no router mutation.
	return syncPendingDir(path)
}
func readCatalogPending() (catalogDomainPending, error) {
	var s catalogDomainPending
	path := catalogPendingPath()
	st, e := os.Lstat(path)
	if e != nil {
		return s, e
	}
	if !st.Mode().IsRegular() || st.Size() > 4096 {
		return s, errors.New("неподтверждённый журнал доменов")
	}
	f, e := os.Open(path)
	if e != nil {
		return s, e
	}
	defer f.Close()
	dec := json.NewDecoder(io.LimitReader(f, 4097))
	dec.DisallowUnknownFields()
	if e = dec.Decode(&s); e != nil {
		return s, e
	}
	if e = dec.Decode(new(any)); e != io.EOF {
		return s, errors.New("неверный хвост журнала доменов")
	}
	if s.Service == "native-auto" || s.Service == "native-manual" || s.Service == "native-ads" || s.Service == "native-vpn-retire" {
		if s.Group != "native-lists" || len(s.Plan) != 0 {
			return s, errors.New("неверный журнал native списков")
		}
		return s, nil
	}
	known := false
	for _, spec := range domainCatalogSpecs {
		if spec.name == s.Service {
			known = true
		}
	}
	if !known || !safeGroup(s.Group) || len(s.Plan) == 0 || len(s.Plan) > 10 {
		return s, errors.New("неверный журнал доменов")
	}
	for _, d := range s.Plan {
		if !catalogDomainSafe(d) {
			return s, errors.New("неверная запись журнала доменов")
		}
	}
	return s, nil
}
func clearCatalogPending() error {
	path := catalogPendingPath()
	if e := os.Remove(path); e != nil {
		return e
	}
	return syncPendingDir(path)
}
func catalogPendingCLI(release bool) error {
	s, e := readCatalogPending()
	if os.IsNotExist(e) && !release {
		fmt.Println("Нет незавершённого обновления доменов")
		return nil
	}
	if e != nil {
		return e
	}
	if !release {
		if s.Service == "native-auto" || s.Service == "native-manual" || s.Service == "native-ads" || s.Service == "native-vpn-retire" {
			fmt.Printf("Незавершённое изменение списков (%s). Сохранение не подтверждено; проверьте настройки Keenetic перед vward domains release.\n", s.Service)
		} else {
			fmt.Printf("Незавершённое обновление: %s (%s), план: %s. Фактическое применение не подтверждено; автоматические обновления списков/маршрутов отложены.\n", s.Service, s.Group, strings.Join(s.Plan, " "))
		}
		return nil
	}
	if e = clearCatalogPending(); e != nil {
		return e
	}
	fmt.Println("Журнал доменов освобождён; настройки Keenetic не изменены")
	return nil
}

// nativeListTxn is scoped to one auto/manual operation while domains.lock
// is held. Persist intent before the first write, including a possible lost
// acknowledgement. A successful transaction plus native save ACK is the
// only automatic release. Failure and process death leave the same durable
// marker used by catalog writers. This does not control external UI saves.
type nativeListTxn struct {
	origin        string
	marked, saved bool
}

// Accept the exact synchronous response, including the format observed on
// KeeneticOS 5.2.2. Do not accept substrings or unrelated copy destinations.
func nativeStartupSaveACK(out string) bool {
	for _, line := range strings.Split(out, "\n") {
		switch strings.TrimSuffix(line, "\r") {
		case "Copied: running-config -> startup-config", `Core::FileSystem::Repository: Copied "flash:startup-config".`:
			return true
		}
	}
	return false
}

func (t *nativeListTxn) call(ctx context.Context, cmd string, call ndmCall) (string, error) {
	if cmd == "show running-config" {
		return call(ctx, cmd)
	}
	if !t.marked {
		if t.origin != "native-auto" && t.origin != "native-manual" && t.origin != "native-ads" && t.origin != "native-vpn-retire" {
			return "", errors.New("неверный тип native операции")
		}
		if e := writeCatalogPending(catalogDomainPending{Service: t.origin, Group: "native-lists"}); e != nil {
			return "", e
		}
		t.marked = true
	}
	out, e := call(ctx, cmd)
	if e == nil && (cmd == "system configuration save" || (t.origin == "native-ads" || t.origin == "native-vpn-retire") && cmd == "copy running-config startup-config" && nativeStartupSaveACK(out)) {
		t.saved = true
	}
	return out, e
}
func (t *nativeListTxn) finish(e error) error {
	if !t.marked || e != nil {
		return e
	}
	if !t.saved {
		return errors.New("сохранение списков не подтверждено; журнал сохранён")
	}
	return clearCatalogPending()
}
