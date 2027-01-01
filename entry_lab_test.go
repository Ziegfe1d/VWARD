//go:build vward_lab

package main

import (
	"bytes"
	"strings"
	"testing"

	"vward/internal/labcli"
)

func TestLabRootCommandParity(t *testing.T) {
	commands := [][]string{nil, {"help"}, {"--help"}, {"version"}, {"--version"}, {"info"}, {"diagnostic"},
		{"logs", "summary"}, {"tunnel", "inventory"}, {"config", "preview"}, {"panel", "preview"}}
	for _, args := range commands {
		var got, gotErr, want, wantErr bytes.Buffer
		code := runLabEntry(args, &got, &gotErr)
		refCode := labcli.Run(args, &want, &wantErr)
		if code != 0 || code != refCode || gotErr.Len() != 0 || !bytes.Equal(got.Bytes(), want.Bytes()) ||
			!bytes.Equal(gotErr.Bytes(), wantErr.Bytes()) {
			t.Fatal("tagged root diverged from verified synthetic runner")
		}
		if strings.HasPrefix(got.String(), "{") {
			if !strings.HasPrefix(got.String(), `{"version":"2.0.0","channel":"LAB","scope":"synthetic","release":false,"data":`) {
				t.Fatal("tagged root missing synthetic scope")
			}
		} else if len(args)==2 && args[0]=="panel" && args[1]=="preview" {
			if !strings.HasPrefix(got.String(),"<!doctype html>") || !strings.Contains(got.String(),"Синтетические данные") || !strings.Contains(got.String(),"LAB") {
				t.Fatal("tagged root missing offline LAB marker")
			}
		} else if !strings.HasPrefix(got.String(), "VWARD 2.0.0 | LAB | NOT RELEASE | synthetic-only\n") {
			t.Fatal("tagged root missing LAB marker")
		}
	}
}

func TestLabRootRejectsOperationalCommands(t *testing.T) {
	for _, args := range [][]string{
		{"start"}, {"stop"}, {"run"}, {"setup"}, {"update"}, {"install"}, {"uninstall"}, {"restore"},
		{"ads"}, {"ads", "test"}, {"domains", "sync"}, {"ip", "sync"}, {"tunnel", "check"},
		{"config", "apply"}, {"reinstall", "recover"}, {"opaque-fixture-marker"},
		{"info", "opaque-fixture-marker"}, {"version", "extra"},
	} {
		var got, gotErr bytes.Buffer
		code := runLabEntry(args, &got, &gotErr)
		if code != 2 || got.Len() != 0 || gotErr.String() != "VWARD LAB | synthetic-only: invalid usage\n" {
			t.Fatal("tagged root accepted or echoed an operational or unknown command")
		}
	}
}
