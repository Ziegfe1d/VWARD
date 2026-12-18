package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/adaptive"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
)

// ruWANPreview accepts a saved private snapshot; it never opens RCI or
// prints the raw configuration. Its output is for model evaluation only.
func ruWANPreview(wan string, input io.Reader, output io.Writer) error {
	const maxConfig = 2 << 20
	data, err := io.ReadAll(io.LimitReader(input, maxConfig+1))
	if err != nil {
		return fmt.Errorf("RU WAN snapshot: %w", err)
	}
	if len(data) > maxConfig || strings.TrimSpace(string(data)) == "" {
		return fmt.Errorf("RU WAN snapshot is empty or too large")
	}
	return json.NewEncoder(output).Encode(adaptive.PreviewRUWAN(ndm.ParseRunning(string(data)), wan))
}
