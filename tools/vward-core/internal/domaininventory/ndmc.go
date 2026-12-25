package domaininventory

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"time"
)

type limitedOutput struct {
	buf  bytes.Buffer
	over bool
}

func (w *limitedOutput) Write(p []byte) (int, error) {
	if len(p) > maxBytes-w.buf.Len() {
		w.over = true
		return 0, errLimit
	}
	return w.buf.Write(p)
}

type errorOutput struct{ seen bool }

func (w *errorOutput) Write(p []byte) (int, error) {
	w.seen = w.seen || len(p) > 0
	return len(p), nil
}

func execReader(path string) reader {
	return func(ctx context.Context, v view) ([]byte, error) {
		var command string
		switch v {
		case running:
			command = "show running-config"
		case startup:
			command = "more flash:startup-config"
		default:
			return nil, errors.New("unsupported read view")
		}
		c, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		cmd := exec.CommandContext(c, path, "-c", command)
		var output limitedOutput
		var diagnostics errorOutput
		cmd.Stdout = &output
		cmd.Stderr = &diagnostics
		cmd.WaitDelay = 250 * time.Millisecond
		err := cmd.Run()
		if output.over {
			return nil, errLimit
		}
		if c.Err() != nil {
			return nil, c.Err()
		}
		if err != nil || diagnostics.seen {
			// Suppress the native response, stderr, path and argv.
			return nil, errors.New("Keenetic read unavailable")
		}
		return output.buf.Bytes(), nil
	}
}
