package main

import (
	"io"

	"vward/internal/labcli"
)

// run preserves the verified standalone reference command test interface.
func run(args []string, out, errOut io.Writer) int {
	return labcli.Run(args, out, errOut)
}
