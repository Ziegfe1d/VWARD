package main

// Bounded layout receipt decoding only. This helper has no production caller:
// it does not read paths, establish ownership, or authorize any mutation.
import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

const layoutReceiptInputMax = 32768

var errLayoutReceiptTooLarge = errors.New("layout receipt exceeds input limit")

func parseLayoutReceipt(r io.Reader) (layoutPlanEvidence, error) {
	var zero layoutPlanEvidence
	if r == nil {
		return zero, errors.New("missing layout receipt reader")
	}
	raw, err := io.ReadAll(io.LimitReader(r, layoutReceiptInputMax+1))
	if len(raw) > layoutReceiptInputMax {
		return zero, errLayoutReceiptTooLarge
	}
	if err != nil {
		return zero, err
	}
	obj, err := strictLayoutReceiptObject(raw, []string{"Schema", "Layout", "Native", "Files"}, 4)
	if err != nil {
		return zero, err
	}
	files, err := strictLayoutReceiptObject(obj["Files"], nil, layoutInspectMaxFiles)
	if err != nil {
		return zero, err
	}
	for _, file := range files {
		if _, err := strictLayoutReceiptObject(file, []string{"SHA", "Mode", "Size"}, 3); err != nil {
			return zero, err
		}
	}
	var proof layoutPlanEvidence
	if err := json.Unmarshal(raw, &proof); err != nil {
		return zero, err
	}
	if _, err := validateLayoutEvidence(proof); err != nil {
		return zero, err
	}
	if (proof.Layout != "legacy" && proof.Layout != "canonical") || !hexDigest(proof.Native) {
		return zero, errors.New("unknown layout evidence")
	}
	return proof, nil
}

func strictLayoutReceiptObject(data []byte, keys []string, limit int) (map[string]json.RawMessage, error) {
	bad := errors.New("invalid layout receipt shape")
	d := json.NewDecoder(bytes.NewReader(data))
	tok, err := d.Token()
	if err != nil || tok != json.Delim('{') {
		return nil, bad
	}
	out := make(map[string]json.RawMessage)
	for d.More() {
		tok, err := d.Token()
		key, ok := tok.(string)
		if err != nil || !ok || len(out) >= limit {
			return nil, bad
		}
		if _, duplicate := out[key]; duplicate {
			return nil, bad
		}
		if keys != nil {
			found := false
			for _, expected := range keys {
				found = found || key == expected
			}
			if !found {
				return nil, bad
			}
		}
		var raw json.RawMessage
		if err := d.Decode(&raw); err != nil || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return nil, bad
		}
		out[key] = raw
	}
	tok, err = d.Token()
	if err != nil || tok != json.Delim('}') || keys != nil && len(out) != len(keys) {
		return nil, bad
	}
	var extra json.RawMessage
	if err := d.Decode(&extra); err != io.EOF {
		return nil, bad
	}
	return out, nil
}
