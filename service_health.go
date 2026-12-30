package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// Diagnostic HTTPS endpoints only, not service/account availability APIs.
// A response (including a regional restriction) is not evidence that the
// application works; a policy HTTP error is not evidence the VPN is broken.
func serviceHealthURL(name string) string {
	switch name {
	case "youtube":
		return "https://www.youtube.com/"
	case "telegram":
		return "https://telegram.org/"
	case "instagram":
		return "https://www.instagram.com/"
	}
	return ""
}

const serviceProbeTimeout = 2500 * time.Millisecond
const serviceFailureThreshold = 3

func parseServiceHealthNames(raw string) ([]string, error) {
	if raw == "" {
		return nil, nil
	}
	names := strings.Split(raw, ",")
	if len(names) > 3 {
		return nil, errors.New("не более трёх сервисов")
	}
	for i, n := range names {
		if serviceHealthURL(n) == "" {
			return nil, errors.New("допустимые сервисы: youtube, telegram, instagram")
		}
		for _, prev := range names[:i] {
			if prev == n {
				return nil, errors.New("повтор сервиса")
			}
		}
	}
	return names, nil
}
func validateServiceHealthConfig(c configuration) error {
	if _, err := parseServiceHealthNames(c.HealthServices); err != nil {
		return err
	}
	if c.HealthServices != "" && !c.AutoServer {
		return errors.New("проверка сервисов требует автоматической смены серверов")
	}
	return nil
}
func serviceHealthArgument(args []string) (string, error) {
	if len(args) == 1 && args[0] == "off" {
		return "", nil
	}
	if len(args) == 0 || len(args) > 3 {
		return "", errors.New("vward health-services [off|youtube telegram instagram]")
	}
	for _, a := range args {
		if serviceHealthURL(a) == "" {
			return "", errors.New("допустимые сервисы: youtube, telegram, instagram")
		}
	}
	raw := strings.Join(args, ",")
	_, e := parseServiceHealthNames(raw)
	return raw, e
}

type serviceHealthOutcome uint8

const (
	serviceUnknown serviceHealthOutcome = iota
	serviceReachable
	serviceTransportFailure
)

func probeHealthService(ctx context.Context, c *http.Client, name string) serviceHealthOutcome {
	link := serviceHealthURL(name)
	if link == "" || ctx.Err() != nil {
		return serviceUnknown
	}
	probeCtx, cancel := context.WithTimeout(ctx, serviceProbeTimeout)
	defer cancel()
	r, e := http.NewRequestWithContext(probeCtx, http.MethodHead, link, nil)
	if e != nil {
		return serviceUnknown
	}
	// The existing proxy transport is used, but enforce no redirects and no
	// cookies even if someone changes the general health client in the future.
	client := *c
	client.Jar = nil
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, e := client.Do(r)
	if ctx.Err() != nil {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		return serviceUnknown
	}
	if e != nil {
		var op *net.OpError
		var ne net.Error
		if errors.Is(e, context.DeadlineExceeded) || errors.Is(e, io.EOF) || errors.Is(e, io.ErrUnexpectedEOF) || errors.As(e, &op) || (errors.As(e, &ne) && ne.Timeout()) {
			return serviceTransportFailure
		}
		return serviceUnknown
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 400 {
		return serviceReachable
	}
	return serviceUnknown
}

// Single daemon-owner monitor. One additional optional probe per successful
// general health tick, round-robin. The global tried set is shared between
// services so mutually exclusive endpoints cannot cause endless switching.
// Only positive observations for ALL selected endpoints on the same live
// server clear the bounded rotation cycle. General health remains authoritative.
type serviceHealthMonitor struct {
	names       []string
	cursor      int
	consecutive [3]uint8
	reached     [3]bool
	observed    [3]bool
	last        [3]serviceHealthOutcome
	tried       []bool
	exhausted   bool
}

func newServiceHealthMonitor(raw string) serviceHealthMonitor {
	names, _ := parseServiceHealthNames(raw)
	return serviceHealthMonitor{names: names}
}
func (h *serviceHealthMonitor) next() string {
	if len(h.names) == 0 {
		return ""
	}
	name := h.names[h.cursor]
	h.cursor = (h.cursor + 1) % len(h.names)
	return name
}
func (h *serviceHealthMonitor) resetSamples() {
	h.consecutive = [3]uint8{}
	h.reached = [3]bool{}
	h.observed = [3]bool{}
	h.last = [3]serviceHealthOutcome{}
	h.exhausted = false
	h.cursor = 0
}
func (h *serviceHealthMonitor) reset() { h.resetSamples(); h.tried = nil }
func (h *serviceHealthMonitor) description() string {
	if len(h.names) == 0 {
		return "Проверка сервисов: выкл"
	}
	parts := make([]string, 0, len(h.names))
	for i, name := range h.names {
		status := "ожидание"
		if h.observed[i] {
			switch h.last[i] {
			case serviceReachable:
				status = "HTTPS ответ"
			case serviceTransportFailure:
				status = fmt.Sprintf("отказ транспорта %d/3", h.consecutive[i])
			default:
				status = "не подтверждено"
			}
		}
		parts = append(parts, name+"="+status)
	}
	suffix := "; не проверяет работу приложения"
	if h.exhausted {
		suffix = "; другие кандидаты исчерпаны, обычная проверка VPN продолжается" + suffix
	}
	return "Проверка сервисов: " + strings.Join(parts, " | ") + suffix
}

// Returns true after adjusting the state to an untried eligible server.
// Automatic country restrictions are already encoded in candidates.
func (h *serviceHealthMonitor) record(s *failoverState, name string, o serviceHealthOutcome) bool {
	i := -1
	for n, x := range h.names {
		if x == name {
			i = n
			break
		}
	}
	if i < 0 || !s.autoServer || s.index < 0 || s.index >= len(s.candidates) {
		return false
	}
	h.observed[i], h.last[i] = true, o
	if o == serviceReachable {
		h.consecutive[i] = 0
		h.reached[i] = true
		all := true
		for n := range h.names {
			if !h.reached[n] {
				all = false
				break
			}
		}
		if all {
			clear(h.tried)
			h.exhausted = false
		}
		return false
	}
	h.reached[i] = false
	if o != serviceTransportFailure {
		h.consecutive[i] = 0
		return false
	}
	if h.consecutive[i] < serviceFailureThreshold {
		h.consecutive[i]++
	}
	if h.consecutive[i] < serviceFailureThreshold {
		return false
	}
	if len(h.tried) != len(s.candidates) {
		h.tried = make([]bool, len(s.candidates))
	}
	h.tried[s.index] = true
	// Preserve preferred-country ordering before considering other countries.
	// Do not immediately revisit a candidate that failed ordinary health.
	for _, preferred := range []bool{true, false} {
		for offset := 1; offset < len(s.candidates); offset++ {
			j := (s.index + offset) % len(s.candidates)
			if h.tried[j] || s.failed[j] || (s.candidates[j].Country == s.preferred) != preferred {
				continue
			}
			s.index = j
			s.slow = 0
			h.resetSamples()
			return true
		}
	}
	h.exhausted = true
	return false
}

// Do not report a successful CLI exit for a rejected or unconfirmed write.
func serviceHealthCLIResult(reply string) (string, error) {
	if msg, ok := strings.CutPrefix(reply, "HEALTH-ERROR "); ok {
		return "", errors.New(msg)
	}
	if !strings.HasPrefix(reply, "Проверка сервисов:") {
		return "", errors.New("неподтверждённый ответ проверки сервисов")
	}
	return reply, nil
}
