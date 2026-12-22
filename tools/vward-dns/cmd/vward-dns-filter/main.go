package main

import (
	"fmt"
	"os"

	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filtercmd"
)

func main() {
	if err := filtercmd.Run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
