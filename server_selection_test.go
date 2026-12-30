package main

import (
	"bufio"
	"bytes"
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func selectionFixtureNodes() []node {
	return []node{
		{Name: "Germany first", Country: "DE", Host: "one.example", ID: "private-id-1", Port: 443, Q: url.Values{"security": {"tls"}}},
		{Name: "Germany duplicate", Country: "DE", Host: "one.example", ID: "private-id-1", Port: 443, Q: url.Values{"security": {"tls"}}},
		{Name: "Germany second", Country: "DE", Host: "two.example", ID: "private-id-2", Port: 443, Q: url.Values{"security": {"tls"}}},
		{Name: "Finland same name", Country: "FI", Host: "three.example", ID: "private-id-3", Port: 443, Q: url.Values{"security": {"tls"}}},
		{Name: "Germany second", Country: "DE", Host: "four.example", ID: "private-id-4", Port: 443, Q: url.Values{"security": {"tls"}}},
		{Name: "unknown", Host: "five.example", ID: "private-id-5", Port: 443, Q: url.Values{"security": {"tls"}}},
	}
}

func TestServerCatalogSelection(t *testing.T) {
	ns := selectionFixtureNodes()
	cat := newServerCatalog(ns)
	if len(cat.entries) != 4 {
		t.Fatal("catalog dedup/exclude unknown", len(cat.entries))
	}
	reply, e := cat.list("DE", 1, ns[2])
	if e != nil {
		t.Fatal(e)
	}
	if len(reply.Rows) != 3 || !reply.Rows[1].Active {
		t.Fatalf("rows %+v", reply)
	}
	for _, r := range reply.Rows {
		if strings.Contains(r.Name, ".example") || strings.Contains(r.Name, "private-id") {
			t.Fatal("secret label")
		}
	}
	n, e := cat.selectServer([]string{reply.Rows[1].Selector})
	if e != nil || n.Host != "two.example" {
		t.Fatal("number selection", e)
	}
	if _, e = cat.selectServer([]string{"DE", "Germany second"}); e == nil {
		t.Fatal("ambiguous name accepted")
	}
	if _, e = newServerCatalog(ns).selectServer([]string{reply.Rows[1].Selector}); e == nil {
		t.Fatal("old generation accepted")
	}
	if _, e = cat.selectServer([]string{"2"}); e == nil {
		t.Fatal("unguarded number accepted")
	}
	if n, e = cat.selectServer([]string{"FI", "Finland same name"}); e != nil || n.Country != "FI" {
		t.Fatal("name selection", e)
	}
}
func TestServerLabelRedacts(t *testing.T) {
	n := selectionFixtureNodes()[0]
	for _, s := range []string{"Germany vless://abc@host", "Germany " + n.ID, "Germany " + n.Host, "Germany\nInjected", "Germany 1.2.3.4", "Germany 11111111-1111-1111-1111-111111111111"} {
		n.Name = s
		if safeServerLabel(n) != "Без имени" {
			t.Fatalf("not redacted: %q", s)
		}
	}
	n.Name = "🇩🇪 Germany-7m(xHTTP)"
	if safeServerLabel(n) != n.Name {
		t.Fatal("valid display lost")
	}
}
func TestExactPreferenceFailoverAndPersistence(t *testing.T) {
	ns := selectionFixtureNodes()
	c := defaults()
	c.Country = "DE"
	c.AutoCountry = true
	c.ServerPreference = serverFingerprint(ns[2])
	s := newFailoverState(ns, c)
	if n, ok := s.current(); !ok || n.Host != ns[2].Host {
		t.Fatal("preferred not first")
	}
	s.failedNode()
	n, _ := s.current()
	if n.Country != "DE" || n.Host != ns[4].Host {
		t.Fatal("failed preference not rotated")
	}
	s = newFailoverState([]node{ns[4], ns[2], ns[0]}, c)
	if n, _ := s.current(); n.Host != ns[2].Host {
		t.Fatal("refresh reordering lost preference")
	}
	s = newFailoverState([]node{ns[4], ns[0]}, c)
	if n, _ := s.current(); n.Host != ns[4].Host {
		t.Fatal("missing pin fallback")
	}
	p := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("VWARD_CONFIG", p)
	if e := os.WriteFile(p, []byte(`{"country":"FI","subscription":"private","future":123}`), 0600); e != nil {
		t.Fatal(e)
	}
	if e := setConfigVPNPreference("DE", c.ServerPreference); e != nil {
		t.Fatal(e)
	}
	b, _ := os.ReadFile(p)
	if !bytes.Contains(b, []byte(`"future": 123`)) || !bytes.Contains(b, []byte(c.ServerPreference)) || bytes.Contains(b, []byte(ns[2].ID)) {
		t.Fatal("bad config write")
	}
	if e := setConfigVPNPreference("FI", c.ServerPreference, "stale"); e == nil {
		t.Fatal("stale subscription accepted")
	}
	if after, _ := os.ReadFile(p); !bytes.Equal(b, after) {
		t.Fatal("stale selection wrote configuration")
	}
	if e := setConfigCountry("FI"); e != nil {
		t.Fatal(e)
	}
	b, _ = os.ReadFile(p)
	if bytes.Contains(b, []byte(c.ServerPreference)) {
		t.Fatal("old preference retained")
	}
}
func TestSetupExactServerBackwardCompatible(t *testing.T) {
	ns := selectionFixtureNodes()
	var out bytes.Buffer
	c, p, e := chooseSetupServer(context.Background(), bufio.NewReader(strings.NewReader("DE?\nDE:2\n")), &out, ns, "FI", nil)
	if e != nil || c != "DE" || p != serverFingerprint(ns[2]) {
		t.Fatal("setup server", c, p, e)
	}
	if strings.Contains(out.String(), ns[2].Host) || strings.Contains(out.String(), ns[2].ID) {
		t.Fatal("setup leak")
	}
	c, p, e = chooseSetupServer(context.Background(), bufio.NewReader(strings.NewReader("DE\n")), &out, ns, "FI", nil)
	if e != nil || c != "DE" || p != "" {
		t.Fatal("old setup", c, p, e)
	}
}
