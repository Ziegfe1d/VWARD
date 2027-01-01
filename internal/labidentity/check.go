package labidentity

import "strings"

// Observed describes only a fixture author's observation, not verified OS state.
type Observed struct {
	Resource          Resource
	Present           bool
	Known             bool
	IdentityConfirmed bool
	Alias             bool
}

// Snapshot is a synthetic enumeration. Completeness is supplied by its author.
type Snapshot struct {
	Complete bool
	Observed []Observed
}

type Status string

const (
	Hold       Status = "HOLD"
	ModelClear Status = "MODEL_CLEAR"
)

type Result struct {
	Status Status
	Reason string
}

func checkHold(reason string) Result {
	return Result{Status: Hold, Reason: reason}
}

func validObservationToken(s string, max int, allowDot bool) bool {
	if len(s) == 0 || len(s) > max {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-' || allowDot && c == '.') {
			return false
		}
	}
	return true
}

func validObservationPath(s string) bool {
	if len(s) == 0 || len(s) > 256 || s[0] != '/' {
		return false
	}
	if s == "/" {
		return true
	}
	for _, segment := range strings.Split(s[1:], "/") {
		if segment == "." || segment == ".." || !validObservationToken(segment, 256, true) {
			return false
		}
	}
	return true
}

// observationKey verifies the bounded lexical representation and discards the
// descriptive name. Resource equality is independent of fixture metadata.
func observationKey(r Resource) (Resource, bool) {
	if !validObservationToken(r.Name, 64, false) || len(r.Value) > 256 {
		return Resource{}, false
	}
	key := Resource{Kind: r.Kind, Value: r.Value, Number: r.Number}
	switch r.Kind {
	case Path:
		if r.Number != 0 || !validObservationPath(r.Value) {
			return Resource{}, false
		}
	case Label:
		if r.Number != 0 || !validObservationToken(r.Value, 64, false) {
			return Resource{}, false
		}
		key.Value = strings.ToLower(r.Value)
	case Port:
		if r.Number == 0 || r.Value != "" {
			return Resource{}, false
		}
	default:
		return Resource{}, false
	}
	return key, true
}

func pathsOverlap(a, b string) bool {
	return a == b || a == "/" || b == "/" ||
		strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

func resourcesOverlap(a, b Resource) bool {
	if a.Kind != b.Kind {
		return false
	}
	switch a.Kind {
	case Path:
		return pathsOverlap(a.Value, b.Value)
	case Label:
		return strings.EqualFold(a.Value, b.Value)
	case Port:
		return a.Number == b.Number
	default:
		return false
	}
}

// Check compares a validated plan against the supplied, bounded synthetic
// snapshot. MODEL_CLEAR means only that this model is consistent; it does not
// prove resource ownership, availability, isolation, or permission to deploy.
func Check(p Plan, s Snapshot) Result {
	canonical, err := Build(p.request)
	if err != nil || len(p.resources) != len(canonical.resources) {
		return checkHold("invalid-plan")
	}
	for i, r := range canonical.resources {
		if r != p.resources[i] {
			return checkHold("invalid-plan")
		}
	}

	if !s.Complete {
		return checkHold("incomplete-snapshot")
	}
	if len(s.Observed) > 256 {
		return checkHold("snapshot-limit")
	}
	seen := make(map[Resource]struct{}, len(s.Observed))
	for _, o := range s.Observed {
		key, ok := observationKey(o.Resource)
		if !ok {
			return checkHold("invalid-observation")
		}
		if _, exists := seen[key]; exists {
			return checkHold("invalid-observation")
		}
		seen[key] = struct{}{}
		if o.IdentityConfirmed && (!o.Present || !o.Known) {
			return checkHold("invalid-observation")
		}
		if !o.Known || o.Alias || o.Present && !o.IdentityConfirmed {
			return checkHold("unknown-identity")
		}
	}
	// Validate the full inventory first: explicit absence can never override
	// conflicting presence, and duplicated observations are inconsistent.
	for _, o := range s.Observed {
		if !o.Present {
			continue
		}
		for _, r := range canonical.resources {
			if resourcesOverlap(r, o.Resource) {
				return checkHold("resource-conflict")
			}
		}
	}
	return Result{Status: ModelClear, Reason: "model-clear"}
}
