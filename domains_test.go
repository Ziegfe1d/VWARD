package main

import (
	"encoding/hex"
	"testing"
)

func TestDNSQuestion(t *testing.T) {
	p, _ := hex.DecodeString("12340100000100000000000003777777076578616d706c6503636f6d0000010001")
	if got := readDNSQuestion(p); got != "www.example.com" {
		t.Fatalf("got %q", got)
	}
	if readDNSQuestion(p[:15]) != "" {
		t.Fatal("truncated accepted")
	}
	p[2] = 0x81
	if readDNSQuestion(p) != "" {
		t.Fatal("response accepted")
	}
}
