package main

import (
	"context"
	"encoding/json"
	"os"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/domaininventory"
)

func main() {
	code := 2
	r := domaininventory.Receipt{State: "hold", Reason: "one_group_required"}
	if len(os.Args) == 2 {
		r = domaininventory.ReadOnly(context.Background(), os.Args[1])
		code = 1
		if r.State == "observed_equal" {
			code = 0
		}
	}
	_ = json.NewEncoder(os.Stdout).Encode(r)
	os.Exit(code)
}
