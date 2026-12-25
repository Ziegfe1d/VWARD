package main

import (
	"encoding/json"
	"errors"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filterprofile"
	"io"
	"strings"
)

// Input is a local assessment, never an ownership/activation token. The result
// explicitly cannot apply anything, including when identity or coverage is supplied.
func reviewFilterPlan(args []string, r io.Reader, w io.Writer) error {
	if len(args) != 0 {
		return errors.New("profile plan expects JSON on stdin")
	}
	raw, err := io.ReadAll(io.LimitReader(r, 4097))
	if err != nil || len(raw) > 4096 {
		return errors.New("invalid or oversized plan input")
	}
	type request struct {
		Budget   *filterprofile.Budget   `json:"budget"`
		Measured *filterprofile.Evidence `json:"measured"`
		RAM      int                     `json:"ram_mib"`
		Vendor   string                  `json:"vendor"`
		Evidence string                  `json:"evidence"`
		Coverage string                  `json:"coverage"`
		Manual   string                  `json:"manual_base"`
		Declined bool                    `json:"declined"`
	}
	var in request
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return err
	}
	if dec.Decode(&struct{}{}) != io.EOF || in.RAM < 1 || in.RAM > 65536 {
		return errors.New("invalid plan input")
	}
	base := filterprofile.BaseCandidate(in.RAM)
	mode := "preview"
	if in.Manual != "" {
		if len(in.Manual) > 64 || strings.IndexFunc(in.Manual, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '.' || r == '_')
		}) >= 0 {
			return errors.New("invalid manual base identifier")
		}
		base = in.Manual
		mode = "manual"
	}
	// Only a known additional rule set justifies offering an extra list. Caller
	// can compute this on staged snapshots using Uncovered; unknown is not partial.
	addon := filterprofile.VendorSuggestion(in.Vendor, in.Evidence == "owner" || in.Evidence == "inventory", in.Declined, in.Coverage != "partial" && in.Coverage != "none")
	resources := "not_measured"
	if in.Budget != nil || in.Measured != nil {
		resources = "incomplete"
		if in.Budget != nil && in.Measured != nil {
			resources = in.Budget.Check(*in.Measured)
		}
	}
	return json.NewEncoder(w).Encode(map[string]string{"base": base, "addon": addon, "mode": mode, "activation": "none", "resources": resources})
}
