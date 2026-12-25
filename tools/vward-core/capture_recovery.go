package main

import (
	"context"
	"errors"
	"syscall"
	"time"
)

type dnsCapture interface {
	Next([]byte) (string, error)
	Close()
}

func readCapture(ctx context.Context, capt dnsCapture, open func() (dnsCapture, error), retryDelay time.Duration, log func(string, string), onName func(string)) error {
	defer func() {
		if capt != nil {
			capt.Close()
		}
	}()
	// Optional readiness keeps existing capture implementations unchanged.
	// Report only state transitions: an unavailable local origin inventory
	// pauses classification, without silently pretending the route engine is idle.
	var originKnown, originReady bool
	observeOrigin := func(c dnsCapture) {
		source, ok := c.(interface{ OriginReady() bool })
		if !ok {
			originKnown = false
			return
		}
		ready := source.OriginReady()
		if originKnown && ready == originReady {
			return
		}
		originKnown, originReady = true, ready
		if ready {
			log("CAPTURE_ORIGIN_READY", "local source inventory verified")
		} else {
			log("CAPTURE_ORIGIN_HOLD", "local source inventory unavailable; automatic classification paused")
		}
	}
	observeOrigin(capt)
	buf := make([]byte, 65536)
	for ctx.Err() == nil {
		name, err := capt.Next(buf)
		observeOrigin(capt)
		if err != nil {
			log("CAPTURE_FAILED", err.Error())
			if !errors.Is(err, syscall.ENETDOWN) && !errors.Is(err, syscall.ENODEV) {
				return err
			}

			// Release the old binding so a recreated bridge can be opened by its new index.
			capt.Close()
			capt = nil
			for capt == nil {
				timer := time.NewTimer(retryDelay)
				select {
				case <-ctx.Done():
					timer.Stop()
					return nil
				case <-timer.C:
				}
				if ctx.Err() != nil {
					return nil
				}
				next, err := open()
				if err == nil {
					capt = next
					log("CAPTURE_RECOVERED", "LAN capture reopened")
					observeOrigin(capt)
				}
			}
			continue
		}
		if name != "" {
			onName(name)
		}
	}
	return nil
}
