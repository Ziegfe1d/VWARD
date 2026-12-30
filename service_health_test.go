package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestServiceHealthSettings(t *testing.T) {
	for _, s := range []string{"", "youtube", "telegram,instagram", "youtube,telegram,instagram"} {
		c := defaults()
		c.HealthServices = s
		if err := validateServiceHealthConfig(c); err != nil {
			t.Fatalf("valid %q: %v", s, err)
		}
	}
	for _, s := range []string{"unknown", "https://example.net", "youtube,youtube", "youtube,", "Youtube", "youtube,telegram,instagram,foo"} {
		c := defaults()
		c.HealthServices = s
		if validateServiceHealthConfig(c) == nil {
			t.Fatalf("accepted %q", s)
		}
	}
	c := defaults()
	c.AutoServer = false
	c.HealthServices = "youtube"
	if validateServiceHealthConfig(c) == nil {
		t.Fatal("accepted automatic service switching with auto_server disabled")
	}
}

type serviceRoundTripper func(*http.Request) (*http.Response, error)

func (f serviceRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestServiceHealthHTTPClassification(t *testing.T) {
	for _, tc := range []struct {
		code int
		err  error
		want serviceHealthOutcome
	}{
		{204, nil, serviceReachable}, {301, nil, serviceReachable}, {403, nil, serviceUnknown}, {429, nil, serviceUnknown}, {451, nil, serviceUnknown}, {500, nil, serviceUnknown}, {404, nil, serviceUnknown},
		{0, &net.OpError{Op: "dial", Err: errors.New("connection refused")}, serviceTransportFailure}, {0, context.DeadlineExceeded, serviceTransportFailure}, {0, errors.New("certificate unknown"), serviceUnknown},
	} {
		c := &http.Client{Transport: serviceRoundTripper(func(r *http.Request) (*http.Response, error) {
			if r.Method != "HEAD" || r.URL.String() != serviceHealthURL("youtube") || r.Header.Get("Cookie") != "" {
				t.Fatalf("unexpected probe %v", r)
			}
			if tc.err != nil {
				return nil, tc.err
			}
			return &http.Response{StatusCode: tc.code, Body: http.NoBody, Header: make(http.Header)}, nil
		}), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		if got := probeHealthService(context.Background(), c, "youtube"); got != tc.want {
			t.Fatalf("code=%d err=%v got=%v want=%v", tc.code, tc.err, got, tc.want)
		}
	}
	c := &http.Client{Transport: serviceRoundTripper(func(*http.Request) (*http.Response, error) { t.Fatal("unknown service probed"); return nil, nil })}
	if got := probeHealthService(context.Background(), c, "unknown"); got != serviceUnknown {
		t.Fatal(got)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := probeHealthService(ctx, c, "youtube"); got != serviceUnknown {
		t.Fatal(got)
	}
}

func TestServiceHealthRoundRobinAndBoundedCycle(t *testing.T) {
	c := defaults()
	c.Country = "DE"
	c.AutoCountry = true
	c.HealthServices = "youtube,telegram"
	s := newFailoverState(failoverNodes(), c)
	h := newServiceHealthMonitor(c.HealthServices)
	if h.next() != "youtube" || h.next() != "telegram" || h.next() != "youtube" {
		t.Fatal("not round-robin")
	}
	for i := 0; i < len(s.candidates); i++ {
		if h.record(&s, "youtube", serviceTransportFailure) || h.record(&s, "youtube", serviceTransportFailure) {
			t.Fatal("single failure switched")
		}
		old := s.index
		switched := h.record(&s, "youtube", serviceTransportFailure)
		if i+1 < len(s.candidates) {
			if !switched || s.index == old {
				t.Fatalf("did not advance at %d", i)
			}
		} else if switched {
			t.Fatal("cycled beyond allowed candidates")
		}
		h.resetSamples()
	}
	for i := 0; i < 10; i++ {
		if h.record(&s, "telegram", serviceTransportFailure) {
			t.Fatal("other service allowed endless cycle")
		}
	}
	h.record(&s, "youtube", serviceReachable)
	h.record(&s, "telegram", serviceReachable)
	for i := 0; i < 2; i++ {
		if h.record(&s, "youtube", serviceTransportFailure) {
			t.Fatal("switched too early after recovery")
		}
	}
	if !h.record(&s, "youtube", serviceTransportFailure) {
		t.Fatal("full recovery did not reset budget")
	}
}
func TestServiceHealthNeutralAndPreferredBoundary(t *testing.T) {
	c := defaults()
	c.Country = "DE"
	c.HealthServices = "youtube"
	s := newFailoverState(failoverNodes(), c)
	h := newServiceHealthMonitor(c.HealthServices)
	for i := 0; i < 2; i++ {
		h.record(&s, "youtube", serviceTransportFailure)
	}
	h.record(&s, "youtube", serviceUnknown)
	for i := 0; i < 2; i++ {
		if h.record(&s, "youtube", serviceTransportFailure) {
			t.Fatal("neutral response did not reset consecutive failures")
		}
	}
	if !h.record(&s, "youtube", serviceTransportFailure) {
		t.Fatal("third failure should rotate")
	}
	h.resetSamples()
	for i := 0; i < 10; i++ {
		if h.record(&s, "youtube", serviceTransportFailure) {
			t.Fatal("cross-country fallback or loop")
		}
	}
	n, _ := s.current()
	if n.Country != "DE" {
		t.Fatal(n.Country)
	}
	if !strings.Contains(h.description(), "youtube") {
		t.Fatal(h.description())
	}
	if serviceProbeTimeout > 3*time.Second {
		t.Fatal("probe not bounded")
	}
}

func TestServiceHealthCLIResult(t *testing.T) {
	for _, s := range []string{"HEALTH-ERROR Не удалось сохранить конфигурацию", "неизвестный ответ", ""} {
		if _, e := serviceHealthCLIResult(s); e == nil {
			t.Fatalf("accepted %q", s)
		}
	}
	if s, e := serviceHealthCLIResult("Проверка сервисов: выкл"); e != nil || s != "Проверка сервисов: выкл" {
		t.Fatalf("valid response %q %v", s, e)
	}
}
