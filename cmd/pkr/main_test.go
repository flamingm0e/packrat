package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// pkr has to start: a flag defined twice panics only when main runs.
func TestStarts(t *testing.T) {
	if os.Getenv("PKR_TEST_MAIN") == "1" {
		os.Args = []string{"pkr", "help"}
		main()
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestStarts$")
	cmd.Env = append(os.Environ(), "PKR_TEST_MAIN=1")
	out, _ := cmd.CombinedOutput()
	if strings.Contains(string(out), "panic:") || !strings.Contains(string(out), "stack check") {
		t.Fatalf("pkr help:\n%s", out)
	}
}
