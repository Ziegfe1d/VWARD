package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filterpack"
	"os"
)

// A stock scoped pilot may consume only the exact currently authorized generation.
// This grants no authority to alter native DNS bindings or infer client identity.
func pilotFilterGeneration(dir string, b filterpack.Budget) (string, error) {
	if !nativeComponentAllowed(nativeMarkerForStore(dir)) {
		return "off", nil
	}
	v, e := filterpack.ReadIntent(dir)
	if e != nil {
		return "", e
	}
	e = filterpack.WithIntent(dir, v.Revision, v.Mode, v.Requested, b, func() error { return nil })
	if e != nil {
		return "", e
	}
	if v.Mode == "off" {
		return "off", nil
	}
	return v.Requested, nil
}

func filterIntentCLI(a []string) error {
	if len(a) == 2 && a[0] == "filter-pilot-selection" {
		if !nativeComponentAllowed(nativeMarkerForStore(a[1])) {
			fmt.Println("off")
			return nil
		}
		v, e := filterpack.ReadIntent(a[1])
		if e != nil {
			return e
		}
		var b filterpack.Budget
		if v.Mode == "on" {
			b, e = localFilterBudget(a[1], 0)
			if e != nil {
				return e
			}
		}
		g, e := pilotFilterGeneration(a[1], b)
		if e != nil {
			return e
		}
		_, e = fmt.Fprintln(os.Stdout, g)
		return e
	}

	if len(a) == 2 && a[0] == "filter-intent-show" {
		v, e := filterpack.ReadIntent(a[1])
		if e != nil {
			return e
		}
		return json.NewEncoder(os.Stdout).Encode(v)
	}
	if len(a) != 5 || a[0] != "filter-intent-set" {
		return errors.New("invalid filter intent operation")
	}
	var b filterpack.Budget
	var e error
	if a[3] == "on" {
		b, e = localFilterBudget(a[1], 0)
		if e != nil {
			return e
		}
	}
	v, e := filterpack.SetIntent(a[1], a[2], a[3], a[4], b)
	if e != nil {
		return e
	}
	return json.NewEncoder(os.Stdout).Encode(v)
}
