package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/adaptive"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/rci"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/router"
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

// No process in VWARD creates this admission record. It is the output of a
// separate firmware acceptance (zones, VPN exclusions and actual client egress).
// Firmware identification and the exact egress interface are verified on each use.
func ruWANCapability(path string, version func() ([]byte, error)) (string, error) {
	const refused = "RU WAN: нет подтверждённой проверки прошивки для этого маршрута"
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 || st.Size() < 77 || st.Size() > 115 {
		return "", fmt.Errorf("%s", refused)
	}
	owner, ok := st.Sys().(*syscall.Stat_t)
	if !ok || owner.Uid != uint32(os.Geteuid()) {
		return "", fmt.Errorf("%s", refused)
	}
	b, err := os.ReadFile(path)
	if err != nil || int64(len(b)) != st.Size() {
		return "", fmt.Errorf("%s", refused)
	}
	f := strings.Fields(string(b))
	if len(f) != 3 || f[0] != "ru-wan-v1" || !adaptive.ValidRUWANInterface(f[2]) {
		return "", fmt.Errorf("%s", refused)
	}
	got, err := version()
	if err != nil || len(got) == 0 || string(b) != fmt.Sprintf("ru-wan-v1 %x %s\n", sha256.Sum256(got), f[2]) {
		return "", fmt.Errorf("%s", refused)
	}
	return f[2], nil
}

// Run only as the child of the S91 admission shell holding the shared lock.
func ruWANApply(mode, etc, lock string) error {
	if mode != "0" && mode != "1" {
		return fmt.Errorf("RU WAN: invalid mode")
	}
	owner, err := os.ReadFile(filepath.Join(lock, "pid"))
	if err != nil || strings.TrimSpace(string(owner)) != strconv.Itoa(os.Getppid()) {
		return fmt.Errorf("RU WAN: routing admission is missing")
	}
	client := rci.New("", false)
	j := &journal.Journal{Dir: defaultJournal}
	var id [12]byte
	if _, err := rand.Read(id[:]); err != nil {
		return err
	}
	enable := mode == "1"
	path := filepath.Join(etc, "ru-wan-accepted")
	readVersion := func() ([]byte, error) { return client.Get("show/version") }
	wan := ""
	if enable {
		wan, err = ruWANCapability(path, readVersion)
		if err != nil {
			return err
		}
	}
	return adaptive.CommitRUWAN(router.New(client, false), j, fmt.Sprintf("ruwan-%x", id[:]), wan, enable, func(expected string) error {
		current, err := ruWANCapability(path, readVersion)
		if err != nil {
			return err
		}
		if current != expected {
			return fmt.Errorf("RU WAN: accepted interface changed")
		}
		return nil
	})
}

// Status for the panel reuses its native configuration read and never writes.
func ruWANStatus(input io.Reader) string {
	const maxConfig = 2 << 20
	b, err := io.ReadAll(io.LimitReader(input, maxConfig+1))
	if err != nil || len(b) > maxConfig || !strings.Contains(string(b), "\ninterface ") && !strings.HasPrefix(string(b), "interface ") {
		return "unknown"
	}
	return adaptive.RUWANStatus(&journal.Journal{Dir: defaultJournal}, ndm.ParseRunning(string(b)))
}
