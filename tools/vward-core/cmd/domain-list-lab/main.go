package main

import (
	"encoding/json"
	"os"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/domainlab"
)

func main() {
	v, code := domainlab.Process(os.Args[1:])
	_ = json.NewEncoder(os.Stdout).Encode(v)
	os.Exit(code)
}
