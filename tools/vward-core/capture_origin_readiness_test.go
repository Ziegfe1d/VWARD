package main

import (
	"context"
	"reflect"
	"testing"
	"time"
)

type originReadyFixture struct {
	ctx    context.Context
	cancel context.CancelFunc
	ready  bool
	n      int
}

func (f *originReadyFixture) OriginReady() bool { return f.ready }
func (f *originReadyFixture) Close()            {}
func (f *originReadyFixture) Next([]byte) (string, error) {
	f.n++
	switch f.n {
	case 1, 2:
		return "", nil
	case 3:
		f.ready = true
		return "client.example.com", nil
	case 4:
		return "client.example.com", nil
	case 5:
		f.ready = false
		return "", nil
	case 6:
		return "", nil
	case 7:
		f.ready = true
		return "again.example.com", nil
	default:
		f.cancel()
		return "", nil
	}
}
func TestCaptureOriginReadinessTransitions(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := &originReadyFixture{ctx: ctx, cancel: cancel}
	var events, names []string
	err := readCapture(ctx, f, nil, time.Millisecond, func(event, detail string) {
		if detail == "" {
			t.Fatal("missing reason", event)
		}
		events = append(events, event)
	}, func(n string) { names = append(names, n) })
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"CAPTURE_ORIGIN_HOLD", "CAPTURE_ORIGIN_READY", "CAPTURE_ORIGIN_HOLD", "CAPTURE_ORIGIN_READY"}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("readiness transitions=%v want=%v", events, want)
	}
	if !reflect.DeepEqual(names, []string{"client.example.com", "client.example.com", "again.example.com"}) {
		t.Fatal("valid observations lost", names)
	}
}
