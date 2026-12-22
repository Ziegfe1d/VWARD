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

// ruWANLegacyPreview limits and decodes a test fixture. No file paths, commands,
// tokens, router URLs or permission assertions are accepted or emitted.
func ruWANLegacyPreview(wan string, input io.Reader, output io.Writer) error {
	const maxFixture = 4 << 20
	data, err := io.ReadAll(io.LimitReader(input, maxFixture+1))
	if err != nil || len(data) > maxFixture {
		return fmt.Errorf("RU WAN offline fixture unreadable or too large")
	}
	dec := json.NewDecoder(strings.NewReader(string(data)))
	open, err := dec.Token()
	if err != nil || open != json.Delim('{') {
		return fmt.Errorf("invalid RU WAN offline fixture")
	}
	var running, startup string
	var protected, selected []string
	seen := map[string]bool{}
	for dec.More() {
		token, err := dec.Token()
		key, ok := token.(string)
		if err != nil || !ok || seen[key] {
			return fmt.Errorf("invalid RU WAN offline fixture field")
		}
		seen[key] = true
		switch key {
		case "running":
			err = dec.Decode(&running)
		case "startup":
			err = dec.Decode(&startup)
		case "protected":
			err = dec.Decode(&protected)
		case "selected":
			err = dec.Decode(&selected)
		default:
			return fmt.Errorf("invalid RU WAN offline fixture field")
		}
		if err != nil {
			return fmt.Errorf("invalid RU WAN offline fixture value")
		}
	}
	close, err := dec.Token()
	if err != nil || close != json.Delim('}') || len(running) > 2<<20 || len(startup) > 2<<20 {
		return fmt.Errorf("invalid RU WAN offline fixture size or framing")
	}
	if _, err := dec.Token(); err != io.EOF {
		return fmt.Errorf("invalid RU WAN offline fixture trailing data")
	}
	return json.NewEncoder(output).Encode(adaptive.PreviewRUWANLegacy(running, startup, wan, protected, selected))
}
