package main

import (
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
	path := catalogPendingPath()
	f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return fmt.Errorf("журнал доменов не создан: %w", e)
	}
	e = json.NewEncoder(f).Encode(catalogDomainPending{svc, id, plan})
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
		fmt.Printf("Незавершённое обновление: %s (%s), план: %s. Фактическое применение не подтверждено; автоматические обновления списков/маршрутов отложены.\n", s.Service, s.Group, strings.Join(s.Plan, " "))
		return nil
	}
	if e = clearCatalogPending(); e != nil {
		return e
	}
	fmt.Println("Журнал доменов освобождён; настройки Keenetic не изменены")
	return nil
}
