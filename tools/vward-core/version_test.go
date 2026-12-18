package main

import (
	"os"
	"os/exec"
	"runtime"
	"testing"
)

func TestComponentVersionCLI(t *testing.T) {
	if os.Getenv("VWARD_VERSION_TEST_CHILD") == "1" {
		os.Args = []string{"vward-core", "version"}
		main()
		os.Exit(0)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestComponentVersionCLI$")
	cmd.Env = append(os.Environ(), "VWARD_VERSION_TEST_CHILD=1")
	got, err := cmd.CombinedOutput()
	want := "vward-core 0.1.0 " + runtime.GOOS + "/" + runtime.GOARCH + " write=selftest,adaptive,list\n"
	if err != nil || string(got) != want {
		t.Fatalf("version CLI = %q, err=%v; want %q", got, err, want)
	}
}
