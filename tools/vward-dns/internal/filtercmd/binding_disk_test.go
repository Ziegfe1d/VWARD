package filtercmd

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestNativeBindingGatedBeforeWriteOrJournal(t *testing.T) {
	d := t.TempDir()
	if err := os.Chmod(d, 0700); err != nil {
		t.Fatal(err)
	}
	b := sampleBinding()
	args := []string{"binding-trial", "-state", d, "-domain", b.Domain,
		"-endpoint", b.Endpoint.String(), "-proof", b.Proof.String()}
	if err := runAdmittedBinding(args); !errors.Is(err, errBindingFrameUnverified) {
		t.Fatalf("unexpected outcome %v", err)
	}
	j := diskBindingJournal{file: filepath.Join(d, "native-binding-trial.json")}
	if _, err := os.Stat(j.file); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unverified native path wrote recovery state")
	}
	if err := j.remember(b); err != nil {
		t.Fatal(err)
	}
	if err := runAdmittedBinding([]string{"binding-restore", "-state", d}); !errors.Is(err, errBindingFrameUnverified) {
		t.Fatalf("unverified native recovery returned %v", err)
	}
	if got, err := j.restoreRead(); err != nil || got != b {
		t.Fatalf("existing recovery was not retained: %v", err)
	}
}

func TestBindingDiskColdProcess(t *testing.T) {
	for _, mode := range []string{"absent", "own", "foreign", "saved", "corrupt"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			child := func(phase string) ([]byte, error) {
				cmd := exec.Command(os.Args[0], "-test.run=^TestBindingDiskChild$", "-test.count=1")
				cmd.Env = append(os.Environ(), "VWARD_BINDING_TEST_MODE="+mode, "VWARD_BINDING_TEST_DIR="+dir,
					"VWARD_BINDING_TEST_PHASE="+phase)
				return cmd.CombinedOutput()
			}
			out, err := child("prepare")
			var stopped *exec.ExitError
			if !errors.As(err, &stopped) || stopped.ExitCode() != 23 {
				t.Fatalf("stand interruption did not stop after journal sync: %v %s", err, out)
			}
			if out, err := child("recover"); err != nil {
				t.Fatalf("fresh test process recovery: %v / %s", err, out)
			}
			_, err = os.Stat(filepath.Join(dir, "intent.private"))
			if mode == "absent" || mode == "own" {
				if !errors.Is(err, os.ErrNotExist) {
					t.Fatal("confirmed stand cleanup left a journal")
				}
			} else if err != nil {
				t.Fatal("unverified stand cleanup removed a journal", err)
			}
		})
	}
}

// The subprocess uses a file-backed production journal and a test-only DNS
// model. Quitting one process proves reopen/fsync visibility; it is not a
// physical power cut, Keenetic frame proof, or permission to restore on Viva.
func TestBindingDiskChild(t *testing.T) {
	mode, dir := os.Getenv("VWARD_BINDING_TEST_MODE"), os.Getenv("VWARD_BINDING_TEST_DIR")
	if dir == "" {
		t.Skip("subprocess helper")
	}
	j := diskBindingJournal{file: filepath.Join(dir, "intent.private")}
	switch os.Getenv("VWARD_BINDING_TEST_PHASE") {
	case "prepare":
		if mode == "corrupt" {
			if err := os.WriteFile(j.file, []byte("{"), 0600); err != nil {
				t.Fatal(err)
			}
		} else if err := j.remember(sampleBinding()); err != nil {
			t.Fatal(err)
		}
		os.Exit(23)
	case "recover":
		rule, err := j.restoreRead()
		if mode == "corrupt" {
			if err == nil {
				t.Fatal("corrupt journal read as owned state")
			}
			return
		}
		if err != nil || rule != sampleBinding() {
			t.Fatal("stand journal reopen mismatch", err)
		}
		d := fakeNative{dropReply: true}
		switch mode {
		case "own":
			d.views = bindingViews{running: ownedRule, live: ownedRule}
		case "foreign":
			d.views = bindingViews{running: foreignRule}
		case "saved":
			d.views = bindingViews{running: ownedRule, live: ownedRule, startup: ownedRule}
		}
		err = restoreBinding(context.Background(), &d, j, rule)
		if (err == nil) != (mode == "absent" || mode == "own") {
			t.Fatalf("stand restore %s: %v", mode, err)
		}
		if mode == "own" {
			if len(d.writes) != 1 || d.writes[0] {
				t.Fatal("own record not removed exactly once")
			}
		} else if len(d.writes) != 0 {
			t.Fatal("unexpected stand writer call")
		}
	default:
		t.Fatal("missing stand subprocess phase")
	}
}
