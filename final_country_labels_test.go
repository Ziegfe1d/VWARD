package main

import (
	"bufio"
	"bytes"
	"context"
	"net/url"
	"strings"
	"testing"
)

func TestFinalSubscriptionExplicitCountryNames(t *testing.T) {
	labels := []struct{ label, want string }{
		{"Russia 1", "RU"}, {"Россия Moscow", "RU"}, {"Russian Federation 2", "RU"},
		{"United States 1", "US"}, {"United Kingdom 1", "GB"},
		{"South Korea 1", "KR"}, {"Hong Kong 1", "HK"}, {"United Arab Emirates 1", "AE"},
		{"Japan 1", "JP"}, {"Казахстан 1", "KZ"}, {"Бразилия 1", "BR"},
		{"🇩🇪 Germany 1", "DE"}, {"FI 1", "FI"}, {"London node", ""}, {"United server", ""}, {"Unknown Russia", ""}, {"Russian server", ""},
	}
	var lines []string
	for _, tc := range labels {
		lines = append(lines, "vless://11111111-1111-1111-1111-111111111111@vpn.example.net:443?security=tls#"+url.PathEscape(tc.label))
	}
	ns, e := parseSubscription([]byte(strings.Join(lines, "\n")))
	if e != nil || len(ns) != len(labels) {
		t.Fatalf("parse %d: %v", len(ns), e)
	}
	for i, tc := range labels {
		if ns[i].Country != tc.want {
			t.Errorf("%q: got %q want %q", tc.label, ns[i].Country, tc.want)
		}
	}
}

func TestFinalExplicitCountryThroughSetupAndFailover(t *testing.T) {
	labels := []string{"Russia one", "Россия two", "Finland one", "Unknown one"}
	var lines []string
	for _, label := range labels {
		lines = append(lines, "vless://11111111-1111-1111-1111-111111111111@vpn.example.net:443?security=tls#"+url.PathEscape(label))
	}
	ns, e := parseSubscription([]byte(strings.Join(lines, "\n")))
	if e != nil {
		t.Fatal(e)
	}
	var out bytes.Buffer
	c := defaults()
	c.Country, e = chooseSetupCountry(context.Background(), bufio.NewReader(strings.NewReader("RU\n")), &out, ns, c.Country, nil)
	if e != nil || c.Country != "RU" || !strings.Contains(out.String(), "RU — 2 серв.") || strings.Contains(out.String(), "vpn.example.net") {
		t.Fatalf("country=%s err=%v output=%q", c.Country, e, out.String())
	}
	c.AutoCountry = true
	state := newFailoverState(ns, c)
	expectFailoverNode(t, &state, labels[0])
	state.failedNode()
	expectFailoverNode(t, &state, labels[1])
	state.failedNode()
	expectFailoverNode(t, &state, labels[2])
	state.failedNode()
	expectFailoverNode(t, &state, labels[0])
}
