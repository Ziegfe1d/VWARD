package main

// Bounded encoded-input contract fixture only. It characterizes the current
// legacy decoder; it is not an authoritative receipt parser or ownership source.
import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestLayoutLegacyDecoderCharacterization(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		mode       os.FileMode
		accepted   bool
	}{
		{"valid", `{"Archive":"synthetic","Native":"synthetic"}`, 0600, true},
		{"unknown-key-permitted", `{"Archive":"synthetic","Native":"synthetic","Extra":true}`, 0600, true},
		{"duplicate-key-permitted", `{"Archive":"first","Archive":"second","Native":"synthetic"}`, 0600, true},
		{"case-key-permitted", `{"archive":"synthetic","native":"synthetic"}`, 0600, true},
		{"missing-key-permitted", `{}`, 0600, true},
		{"incomplete", `{"Archive":`, 0600, false},
		{"trailing", `{} {}`, 0600, false},
		{"wrong-mode", `{}`, 0644, false},
		{"exact-byte-limit", `{}` + strings.Repeat(" ", 32766), 0600, true},
		{"over-byte-limit", `{}` + strings.Repeat(" ", 32767), 0600, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := makeLayoutFixture(t, "legacy")
			if err := os.WriteFile(f.paths.Legacy.Journal, []byte(tc.body), tc.mode); err != nil {
				t.Fatal(err)
			}
			before := layoutFixtureSnapshot(t, f.root)
			var got reinstallJournal
			for i := 0; i < 2; i++ {
				err := readReinstallJSON(f.paths.Legacy.Journal, &got)
				if (err == nil) != tc.accepted {
					t.Fatal("legacy decoder characterization changed")
				}
			}
			// Decoder success alone is not validated recovery or ownership.
			if err := f.paths.Legacy.recover(fixtureNativeFingerprint); err == nil {
				t.Fatal("synthetic invalid legacy journal authorized recovery")
			}
			assertLayoutUnchanged(t, f.root, before)
		})
	}
}

func strictLayoutFixtureObject(data []byte, keys []string, limit int) (map[string]json.RawMessage, error) {
	bad := errors.New("invalid synthetic receipt shape")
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

func decodeLayoutReceiptFixture(path string) (layoutPlanEvidence, error) {
	var proof layoutPlanEvidence
	var raw json.RawMessage
	// Existing source checks size/mode before ReadFile. Fixture has no
	// competing writers; this is not an atomic production read guarantee.
	if err := readReinstallJSON(path, &raw); err != nil {
		return proof, err
	}
	obj, err := strictLayoutFixtureObject(raw, []string{"Schema", "Layout", "Native", "Files"}, 4)
	if err != nil {
		return proof, err
	}
	files, err := strictLayoutFixtureObject(obj["Files"], nil, 64)
	if err != nil {
		return proof, err
	}
	for _, file := range files {
		if _, err := strictLayoutFixtureObject(file, []string{"SHA", "Mode", "Size"}, 3); err != nil {
			return proof, err
		}
	}
	if err := json.Unmarshal(raw, &proof); err != nil {
		return proof, err
	}
	_, err = validateLayoutEvidence(proof)
	if err == nil && (proof.Layout != "legacy" && proof.Layout != "canonical" || !hexDigest(proof.Native)) {
		err = errors.New("unknown synthetic layout evidence")
	}
	return proof, err
}

func TestLayoutEncodedReceiptFixture(t *testing.T) {
	for _, variant := range []string{"valid", "unknown", "duplicate", "case-key", "missing", "null", "schema", "file-duplicate", "file-unknown", "file-missing", "file-null", "trailing", "oversize", "file-count", "wrong-digest", "missing-proof-file", "native-drift"} {
		t.Run(variant, func(t *testing.T) {
			f := makeLayoutFixture(t, "legacy")
			proof := f.proof
			switch variant {
			case "schema":
				proof.Schema = 99
			case "file-count":
				for i := len(proof.Files); i <= 64; i++ {
					proof.Files[filepath.Join("home", strings.Repeat("x", i))] = layoutFileEvidence{SHA: fixtureNativeFingerprint, Mode: 0600}
				}
			case "wrong-digest":
				ev := proof.Files["home/config.json"]
				ev.SHA = fixtureNativeFingerprint
				proof.Files["home/config.json"] = ev
			case "missing-proof-file":
				delete(proof.Files, "home/ads/enabled")
			case "native-drift":
				proof.Native = strings.Repeat("b", 64)
			}
			raw, err := json.Marshal(proof)
			if err != nil {
				t.Fatal(err)
			}
			body := string(raw)
			switch variant {
			case "unknown":
				body = strings.Replace(body, `"Schema":1`, `"Schema":1,"Unknown":1`, 1)
			case "duplicate":
				body = strings.Replace(body, `"Schema":1`, `"Schema":1,"Schema":1`, 1)
			case "case-key":
				body = strings.Replace(body, `"Schema":1`, `"schema":1`, 1)
			case "missing":
				body = strings.Replace(body, `"Schema":1,`, "", 1)
			case "null":
				body = strings.Replace(body, `"Schema":1`, `"Schema":null`, 1)
			case "file-duplicate":
				body = strings.Replace(body, `"Mode":384`, `"Mode":384,"Mode":384`, 1)
			case "file-unknown":
				body = strings.Replace(body, `"Mode":384`, `"Mode":384,"Unknown":1`, 1)
			case "file-missing":
				body = strings.Replace(body, `"Mode":384,`, "", 1)
			case "file-null":
				body = strings.Replace(body, `"Mode":384`, `"Mode":null`, 1)
			case "trailing":
				body += "{}"
			case "oversize":
				body += strings.Repeat(" ", 32769-len(body))
			}
			if variant != "valid" && variant != "wrong-digest" && variant != "missing-proof-file" && variant != "native-drift" &&
				variant != "schema" && variant != "file-count" && body == string(raw) {
				t.Fatal("fixture did not construct malformed receipt")
			}
			path := filepath.Join(f.root, "fixture-receipt.json")
			if err := os.WriteFile(path, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
			before := layoutFixtureSnapshot(t, f.root)
			parsed := variant == "valid" || variant == "wrong-digest" || variant == "missing-proof-file" || variant == "native-drift"
			for i := 0; i < 2; i++ {
				got, err := decodeLayoutReceiptFixture(path)
				if (err == nil) != parsed {
					t.Fatal("encoded receipt shape/bounds classification differs")
				}
				if !parsed {
					continue
				}
				if !reflect.DeepEqual(got, proof) {
					t.Fatal("valid encoded proof changed on decode")
				}
				// A parseable input supplies no authority. The isolated plan
				// requires observed matching data and fingerprint.
				p, err := inspectReinstallLayout(f.paths, got, func() (string, error) { return fixtureNativeFingerprint, nil })
				if variant == "valid" {
					if err != nil || p.Mode != "migrate" {
						t.Fatal("known synthetic proof not recognized")
					}
				} else if err == nil {
					t.Fatal("parseable but unmatched evidence accepted")
				}
			}
			assertLayoutUnchanged(t, f.root, before)
		})
	}
}
