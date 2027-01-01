package tunnelinventory

// Choice describes a preference over fixture IDs only. An empty ID requests
// a recommendation of the sole confirmed configured candidate.
type Choice struct{ ID string }

type Status string

const (
	Hold          Status = "HOLD"
	ModelSelected Status = "MODEL_SELECTED"
)

// Result describes a model outcome, not permission to change network settings.
type Result struct {
	Status Status
	Reason string
	ID     string
}

func selectHold(reason string) Result {
	return Result{Status: Hold, Reason: reason}
}

func selected(e Entry) Result {
	return Result{Status: ModelSelected, Reason: "model-selected", ID: e.ID}
}

// Select recommends a confirmed candidate in a complete synthetic inventory.
// It neither accesses real interfaces nor modifies the inventory.
func Select(inv Inventory, choice Choice) Result {
	if !inv.valid {
		return selectHold("invalid-inventory")
	}
	if !inv.complete {
		return selectHold("incomplete-snapshot")
	}
	for _, entry := range inv.entries {
		if entry.Uncertain {
			return selectHold("unknown-evidence")
		}
	}
	if choice.ID != "" {
		if !validID(choice.ID) {
			return selectHold("invalid-choice")
		}
		for _, entry := range inv.entries {
			if entry.ID != choice.ID {
				continue
			}
			if !entry.Candidate {
				return selectHold("not-candidate")
			}
			if !entry.Ready {
				return selectHold("not-ready")
			}
			return selected(entry)
		}
		return selectHold("not-found")
	}
	var candidate Entry
	count := 0
	for _, entry := range inv.entries {
		if !entry.Candidate {
			continue
		}
		count++
		if count > 1 {
			return selectHold("multiple-candidates")
		}
		candidate = entry
	}
	if count == 0 {
		return selectHold("no-candidate")
	}
	if !candidate.Ready {
		return selectHold("not-ready")
	}
	return selected(candidate)
}
