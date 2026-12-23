package main

import (
	"encoding/json"
	"errors"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filterpack"
	"os"
)

func filterIntentCLI(a []string) error {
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
