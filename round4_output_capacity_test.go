package main

import (
	"bytes"
	"context"
	"testing"
)

func TestNativeOutputBackingCapacityBound(t *testing.T) {
	for _, size := range []int{10000, 15361, 8001, 32767} {
		ctx, cancel := context.WithCancel(context.Background())
		w := nativeOutput{cancel: cancel}
		chunk := bytes.Repeat([]byte{'x'}, size)
		for w.buf.Len() < nativeOutputLimit {
			p := chunk
			if left := nativeOutputLimit - w.buf.Len(); left < len(p) {
				p = p[:left]
			}
			n, e := w.Write(p)
			if e != nil || n != len(p) {
				t.Fatalf("valid size %d: %d %v", size, n, e)
			}
			if w.buf.Cap() > nativeOutputLimit {
				t.Fatalf("chunk %d: backing capacity %d exceeds %d", size, w.buf.Cap(), nativeOutputLimit)
			}
		}
		if !bytes.Equal(w.buf.Bytes(), bytes.Repeat([]byte{'x'}, nativeOutputLimit)) {
			t.Fatal("data changed")
		}
		if n, e := w.Write([]byte{'y'}); n != 0 || e == nil || !w.overflow || ctx.Err() == nil {
			t.Fatalf("overflow: %d %v", n, e)
		}
		cancel()
	}
}
