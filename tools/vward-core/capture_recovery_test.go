package main

import (
	"context"
	"reflect"
	"syscall"
	"testing"
	"time"
)

type testCapture struct {
	next   func() (string, error)
	closed bool
}

func (c *testCapture) Next([]byte) (string, error) { return c.next() }
func (c *testCapture) Close()                      { c.closed = true }

func TestCaptureRecoversAfterLANDown(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()

	first := &testCapture{next: func() (string, error) { return "", syscall.ENETDOWN }}
	second := &testCapture{next: func() (string, error) { return "example.org", nil }}
	attempts := 0
	open := func() (dnsCapture, error) {
		attempts++
		if !first.closed {
			t.Fatal("old socket remained open")
		}
		if attempts == 1 {
			return nil, syscall.ENODEV
		}
		return second, nil
	}

	var events []string
	err := readCapture(ctx, first, open, 0, func(event, _ string) {
		events = append(events, event)
	}, func(name string) {
		if name != "example.org" {
			t.Errorf("received %q", name)
		}
		stop()
	})
	if err != nil || attempts != 2 || !second.closed {
		t.Fatalf("err=%v, attempts=%d, replacement closed=%v", err, attempts, second.closed)
	}
	if want := []string{"CAPTURE_FAILED", "CAPTURE_RECOVERED"}; !reflect.DeepEqual(events, want) {
		t.Fatalf("events=%v, want %v", events, want)
	}
}

func TestCaptureShutdownDuringLANDown(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	capt := &testCapture{next: func() (string, error) { return "", syscall.ENETDOWN }}
	err := readCapture(ctx, capt, func() (dnsCapture, error) {
		t.Fatal("reopened after shutdown")
		return nil, syscall.ENODEV
	}, time.Hour, func(event, _ string) {
		if event == "CAPTURE_FAILED" {
			stop()
		}
	}, func(name string) { t.Errorf("unexpected name %q", name) })
	if err != nil || !capt.closed {
		t.Fatalf("err=%v, capture closed=%v", err, capt.closed)
	}
}
