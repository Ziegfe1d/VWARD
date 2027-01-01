//go:build vward_lab

package main

import (
	"io"
	"os"

	"vward/internal/labcli"
)

// runLabEntry is the explicitly synthetic command entry; no legacy fallback.
func runLabEntry(args []string, out, errOut io.Writer) int {
	return labcli.Run(args, out, errOut)
}

func main() {
	os.Exit(runLabEntry(os.Args[1:], os.Stdout, os.Stderr))
}
