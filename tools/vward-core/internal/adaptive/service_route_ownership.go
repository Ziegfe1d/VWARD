package adaptive

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
)

// The latest transition is written before the router operation. The existing
// journal decides which of its images is authoritative after a restart.
type serviceRouteOwnership struct {
	Operation string             `json:"operation"`
	Before    *OwnedServiceRoute `json:"before"`
	After     *OwnedServiceRoute `json:"after"`
}

func serviceOwnershipPath(j *journal.Journal, service string) string {
	return filepath.Join(j.Dir, ".service-routes", ServiceRouteGroup(service)+".json")
}

func saveServiceOwnership(j *journal.Journal, service string, value serviceRouteOwnership) error {
	path := serviceOwnershipPath(j, service)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".ownership-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := json.NewEncoder(f).Encode(value); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// RecoverServiceRouteOwnership checks the recorded image against the running
// configuration. A missing, changed or unresolved proof is never adopted.
func RecoverServiceRouteOwnership(j *journal.Journal, model *ndm.Model, service string) (*OwnedServiceRoute, error) {
	file := serviceOwnershipPath(j, service)
	st, err := os.Lstat(file)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Mode().Perm() != 0o600 || st.Size() > 4096 {
		return nil, fmt.Errorf("service route: invalid ownership record")
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var saved serviceRouteOwnership
	if err := json.Unmarshal(data, &saved); err != nil || saved.Operation == "" {
		return nil, fmt.Errorf("service route: unreadable ownership record")
	}
	var owned *OwnedServiceRoute
	switch j.State(saved.Operation) {
	case "absent", "failed":
		owned = saved.Before
	case "done":
		if !j.Saved(saved.Operation) {
			return nil, fmt.Errorf("service route: configuration save is unverified for %s", saved.Operation)
		}
		owned = saved.After
	default:
		return nil, fmt.Errorf("service route: unresolved ownership transaction %s", saved.Operation)
	}
	group := ServiceRouteGroup(service)
	if owned != nil && ((!vpnPolicy(owned.Policy) && owned.Policy != ServiceDirect) || model.Groups[group] == nil || owned.Image != ServiceRouteImageFor(model, group)) {
		return nil, fmt.Errorf("service route: %s changed after its ownership was recorded", group)
	}
	return owned, nil
}
