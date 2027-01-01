package configtransfer

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestTransferRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		input, canonical string
	}{
		{fullFixture, fullFixture},
		{`{"components":{"intent":"vpn"},"schema":1}`, `{"schema":1,"components":{"intent":"vpn"}}`},
		{`{"schema":1,"components":{"intent":"ads"}}`, `{"schema":1,"components":{"intent":"ads"}}`},
		{`{"failover":{"max_health_latency_ms":0,"auto_country":false,"auto_server":false},"schema":1}`, `{"schema":1,"failover":{"auto_server":false,"auto_country":false,"max_health_latency_ms":0}}`},
		{`{"schema":1,"failover":{"auto_server":true,"auto_country":true,"max_health_latency_ms":100}}`, `{"schema":1,"failover":{"auto_server":true,"auto_country":true,"max_health_latency_ms":100}}`},
		{`{"schema":1,"failover":{"auto_server":true,"auto_country":true,"max_health_latency_ms":5000}}`, `{"schema":1,"failover":{"auto_server":true,"auto_country":true,"max_health_latency_ms":5000}}`},
	} {
		v := transfer(t, tc.input)
		b, err := v.JSON()
		if err != nil || string(b) != tc.canonical {
			t.Fatalf("unexpected canonical wire: %s %v", b, err)
		}
		roundTrip := transfer(t, string(b))
		b2, err := roundTrip.JSON()
		if err != nil || !bytes.Equal(b, b2) {
			t.Fatal("non-canonical round trip")
		}
	}
}

func TestTransferRejectsInvalid(t *testing.T) {
	cases := []string{
		`{}`, `[]`, `null`, `true`, `{"schema":1}`,
		`{"components":{"intent":"all"}}`,
		`{"schema":2,"components":{"intent":"all"}}`,
		`{"schema":"1","components":{"intent":"all"}}`,
		`{"schema":null,"components":{"intent":"all"}}`,
		`{"schema":1.0,"components":{"intent":"all"}}`,
		`{"schema":1e0,"components":{"intent":"all"}}`,
		`{"schema":1,"schema":1,"components":{"intent":"all"}}`,
		`{"schema":1,"components":{"intent":"all"},"components":{"intent":"all"}}`,
		`{"schema":1,"components":{"intent":"all","intent":"vpn"}}`,
		`{"schema":1,"components":{"intent":"all","\u0069ntent":"vpn"}}`,
		`{"schema":1,"components":null}`,
		`{"schema":1,"components":[]}`,
		`{"schema":1,"components":{}}`,
		`{"schema":1,"components":{"intent":null}}`,
		`{"schema":1,"components":{"intent":true}}`,
		`{"schema":1,"components":{"intent":"unknown"}}`,
		`{"schema":1,"components":{"intent":"ALL"}}`,
		`{"schema":1,"components":{"intent":"all","other":true}}`,
		`{"schema":1,"components":{"intent":"all"},"extra":false}`,
		`{"schema":1,"failover":null}`,
		`{"schema":1,"failover":{"auto_server":true,"auto_country":false}}`,
		`{"schema":1,"failover":{"auto_server":true,"auto_country":null,"max_health_latency_ms":100}}`,
		`{"schema":1,"failover":{"auto_server":null,"auto_country":false,"max_health_latency_ms":100}}`,
		`{"schema":1,"failover":{"auto_server":true,"auto_country":false,"max_health_latency_ms":null}}`,
		`{"schema":1,"failover":{"auto_server":"true","auto_country":false,"max_health_latency_ms":100}}`,
		`{"schema":1,"failover":{"auto_server":false,"auto_country":true,"max_health_latency_ms":100}}`,
		`{"schema":1,"failover":{"auto_server":true,"auto_server":true,"auto_country":false,"max_health_latency_ms":100}}`,
		`{"schema":1,"failover":{"auto_server":true,"auto_country":false,"auto_country":false,"max_health_latency_ms":100}}`,
		`{"schema":1,"failover":{"auto_server":true,"auto_country":false,"max_health_latency_ms":100,"max_health_latency_ms":500}}`,
		`{"schema":1,"failover":{"auto_server":true,"auto_country":false,"max_health_latency_ms":99}}`,
		`{"schema":1,"failover":{"auto_server":true,"auto_country":false,"max_health_latency_ms":5001}}`,
		`{"schema":1,"failover":{"auto_server":true,"auto_country":false,"max_health_latency_ms":65536}}`,
		`{"schema":1,"failover":{"auto_server":true,"auto_country":false,"max_health_latency_ms":-1}}`,
		`{"schema":1,"failover":{"auto_server":true,"auto_country":false,"max_health_latency_ms":100.0}}`,
		`{"schema":1,"failover":{"auto_server":true,"auto_country":false,"max_health_latency_ms":1e2}}`,
		`{"schema":1,"failover":{"auto_server":true,"auto_country":false,"max_health_latency_ms":"100"}}`,
		`{"schema":1,"failover":{"auto_server":true,"auto_country":false,"max_health_latency_ms":100,"extra":true}}`,
		fullFixture + `{}`, fullFixture + `null`, fullFixture + `x`, fullFixture[:len(fullFixture)-1],
	}
	for i, input := range cases {
		v, err := Decode([]byte(input))
		if !errors.Is(err, ErrHold) || err.Error() != ErrHold.Error() {
			t.Errorf("case %d: want fixed HOLD, got %v", i, err)
		}
		if _, err := v.JSON(); !errors.Is(err, ErrHold) {
			t.Errorf("case %d: invalid transfer rendered", i)
		}
	}
}

func TestTransferOnlyAllowlist(t *testing.T) {
	b, err := transfer(t, fullFixture).JSON()
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(b, &top); err != nil || len(top) != 3 {
		t.Fatal("unexpected top-level schema")
	}
	for _, k := range []string{"schema", "components", "failover"} {
		if _, ok := top[k]; !ok {
			t.Errorf("missing key %s", k)
		}
	}
	var components map[string]json.RawMessage
	var failover map[string]json.RawMessage
	if err := json.Unmarshal(top["components"], &components); err != nil || len(components) != 1 || string(components["intent"]) != `"all"` {
		t.Fatal("unexpected components schema")
	}
	if err := json.Unmarshal(top["failover"], &failover); err != nil || len(failover) != 3 {
		t.Fatal("unexpected failover schema")
	}
	for _, k := range []string{"auto_server", "auto_country", "max_health_latency_ms"} {
		if _, ok := failover[k]; !ok {
			t.Errorf("missing key %s", k)
		}
	}
	const marker = "synthetic_unsupported_member"
	for _, input := range []string{
		`{"schema":1,"components":{"intent":"all"},"` + marker + `":true}`,
		`{"schema":1,"components":{"intent":"` + marker + `"}}`,
		`{"schema":1,"failover":{"auto_server":true,"auto_country":false,"max_health_latency_ms":100,"` + marker + `":null}}`,
	} {
		_, err := Decode([]byte(input))
		if !errors.Is(err, ErrHold) || strings.Contains(err.Error(), marker) {
			t.Fatal("unsupported member was accepted or echoed")
		}
	}
}

func TestTransferBoundsAndDeterminism(t *testing.T) {
	if _, err := (Transfer{}).JSON(); !errors.Is(err, ErrHold) {
		t.Fatal("zero transfer rendered")
	}
	if _, err := (PreviewResult{}).JSON(); !errors.Is(err, ErrHold) {
		t.Fatal("zero preview rendered")
	}
	const cap = 4096
	exact := fullFixture + strings.Repeat(" ", cap-len(fullFixture))
	v := transfer(t, exact)
	if _, err := Decode([]byte(exact + " ")); !errors.Is(err, ErrHold) {
		t.Fatal("oversized transfer accepted")
	}
	input := []byte(fullFixture)
	independent, err := Decode(input)
	if err != nil {
		t.Fatal(err)
	}
	for i := range input {
		input[i] = 'X'
	}
	for _, x := range []Transfer{v, independent} {
		b, err := x.JSON()
		if err != nil || string(b) != fullFixture || len(b) > cap {
			t.Fatal("incorrect bounded transfer")
		}
		b[0] = 'X'
		b2, err := x.JSON()
		if err != nil || string(b2) != fullFixture {
			t.Fatal("transfer bytes alias")
		}
	}
	p, err := Preview(v, independent)
	if err != nil {
		t.Fatal(err)
	}
	first, err := p.JSON()
	if err != nil || len(first) > cap {
		t.Fatal("unbounded preview")
	}
	copyOfFirst := append([]byte(nil), first...)
	first[0] = 'X'
	second, err := p.JSON()
	if err != nil || !bytes.Equal(second, copyOfFirst) {
		t.Fatal("preview bytes alias")
	}
}

func BenchmarkDecode(b *testing.B) {
	fixture := []byte(fullFixture)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Decode(fixture); err != nil {
			b.Fatal(err)
		}
	}
}
