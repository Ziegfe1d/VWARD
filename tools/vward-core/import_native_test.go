package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/rci"
)

func impImage(rows []string, foreign string) string {
	return "! $$$ Model: Fixture\n! $$$ Version: 5.01.C.10.0-0\n! $$$ Agent: default\nsystem\n hostname " + foreign + "\n!\ninterface Foo\n!\nobject-group fqdn local-list\n    " + strings.Join(rows, "\n    ") + "\n!\n"
}
func TestNativeImportEvidence(t *testing.T) {
	for _, fault := range []string{"", "flash_stale", "save_empty_ack", "save_post_lost", "foreign_change", "stale_confirm", "read_rejected"} {
		t.Run("case_"+fault, func(t *testing.T) {
			_, _, p := newImportTest(t)
			j := &journal.Journal{Dir: filepath.Join(t.TempDir(), "j")}
			rows := []string{"include old.example"}
			foreign := "one"
			flash := impImage(rows, foreign)
			writes, saves := 0, 0
			read := func(saved bool) (string, error) {
				if saved {
					return flash, nil
				}
				if fault == "read_rejected" {
					return "", errors.New("native unavailable")
				}
				return impImage(rows, foreign), nil
			}
			send := func(c []string) ([]rci.Result, error) {
				if len(c) == 1 && c[0] == "system configuration save" {
					saves++
					if fault != "save_post_lost" {
						flash = impImage(rows, foreign)
					}
					if fault == "save_empty_ack" {
						return []rci.Result{{}}, nil
					}
					return []rci.Result{{Status: "message"}}, nil
				}
				writes++
				for _, v := range c {
					f := strings.Fields(v)
					if len(f) != 5 {
						return nil, fmt.Errorf("unexpected %q", v)
					}
					rows = append(rows, strings.Join(f[3:], " "))
				}
				if fault == "foreign_change" {
					foreign = "two"
				}
				return make([]rci.Result, len(c)), nil
			}
			wrap := func() *nativeImportRouter { return &nativeImportRouter{group: p.Target, read: read, send: send} }
			a, e := portableImport(wrap(), j, p, "", "user")
			if fault == "read_rejected" {
				if e == nil || writes != 0 {
					t.Fatal("unreadable accepted")
				}
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			if fault == "stale_confirm" {
				foreign = "two"
				flash = impImage(rows, foreign)
			}
			if fault == "flash_stale" {
				flash = impImage(rows, "other")
			}
			_, e = portableImport(wrap(), j, p, a.Token, "user")
			switch fault {
			case "":
				if e != nil || writes != 1 || saves != 1 || j.Gate() != nil {
					t.Fatalf("e=%v w=%d s=%d", e, writes, saves)
				}
			case "flash_stale", "stale_confirm":
				if e == nil || writes != 0 || saves != 0 {
					t.Fatalf("unsafe stale write: %v %d %d", e, writes, saves)
				}
			case "foreign_change":
				if e == nil || writes != 1 || saves != 0 || j.Gate() == nil {
					t.Fatalf("foreign save: %v %d %d", e, writes, saves)
				}
			default:
				if e == nil || writes != 1 || saves != 1 || j.Gate() == nil {
					t.Fatalf("false success/repeat: %v %d %d", e, writes, saves)
				}
			}
		})
	}
}
