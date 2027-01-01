package main

import (
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
	"testing/iotest"
)

type layoutReceiptReadCounter struct {
	io.Reader
	bytes int
}

func (r *layoutReceiptReadCounter) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	r.bytes += n
	return n, err
}

type layoutReceiptErrorReader struct {
	err error
}

func (r layoutReceiptErrorReader) Read([]byte) (int, error) { return 0, r.err }

func TestLayoutReceiptReaderBoundaries(t *testing.T) {
	f := makeLayoutFixture(t, "legacy")
	raw, err := json.Marshal(f.proof)
	if err != nil {
		t.Fatal(err)
	}
	const limit = 32768
	exact := string(raw) + strings.Repeat(" ", limit-len(raw))
	injected := errors.New("synthetic read failure")
	for _, tc := range []struct {
		name      string
		reader    io.Reader
		accepted  bool
		wantError error
		maxRead   int
	}{
		{"normal", strings.NewReader(string(raw)), true, nil, len(raw)},
		{"one-byte-short-reads", iotest.OneByteReader(strings.NewReader(string(raw))), true, nil, len(raw)},
		{"data-with-eof", iotest.DataErrReader(strings.NewReader(string(raw))), true, nil, len(raw)},
		{"exact-byte-limit", strings.NewReader(exact), true, nil, limit},
		{"one-byte-overflow", strings.NewReader(exact + " "), false, errLayoutReceiptTooLarge, limit + 1},
		{"large-overflow", strings.NewReader(exact + strings.Repeat(" ", limit)), false, errLayoutReceiptTooLarge, limit + 1},
		{"empty", strings.NewReader(""), false, nil, 0},
		{"truncated", strings.NewReader(string(raw[:len(raw)-1])), false, nil, len(raw) - 1},
		{"trailing", strings.NewReader(string(raw) + "{}"), false, nil, len(raw) + 2},
		{"read-error-first", layoutReceiptErrorReader{injected}, false, injected, 0},
		{"read-error-mid", io.MultiReader(strings.NewReader(string(raw[:12])), layoutReceiptErrorReader{injected}), false, injected, 12},
		{"read-error-after-valid-json", io.MultiReader(strings.NewReader(string(raw)), layoutReceiptErrorReader{injected}), false, injected, len(raw)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader := &layoutReceiptReadCounter{Reader: tc.reader}
			got, err := parseLayoutReceipt(reader)
			if reader.bytes > tc.maxRead {
				t.Fatal("reader exceeded input boundary")
			}
			if (err == nil) != tc.accepted {
				t.Fatalf("receipt read classification differs: %v", err)
			}
			if tc.wantError != nil && !errors.Is(err, tc.wantError) {
				t.Fatal("expected read or overflow error not preserved")
			}
			if tc.accepted {
				if !reflect.DeepEqual(got, f.proof) {
					t.Fatal("successful parse changed typed receipt")
				}
			} else if !reflect.DeepEqual(got, layoutPlanEvidence{}) {
				t.Fatal("rejected parser returned partial evidence")
			}
		})
	}
}

var errLayoutReceiptTooLarge = errors.New("receipt too large")

// RED only. Removed before implementing the actual parser.
func parseLayoutReceipt(io.Reader) (layoutPlanEvidence, error) {
	return layoutPlanEvidence{}, errors.New("receipt parser not implemented")
}
