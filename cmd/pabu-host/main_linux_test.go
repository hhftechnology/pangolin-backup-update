//go:build linux

package main

import (
	"os/exec"
	"strings"
	"testing"
)

func TestPabuHostBinaryEnforcesProtocol(t *testing.T) {
	// Build and invoke the actual pabu-host binary with a rejected command and empty enrollment.
	out, err := exec.Command("go", "run", ".", "--help").CombinedOutput()
	if err != nil {
		t.Fatalf("--help failed: %v\n%s", err, out)
	}
	cmd := exec.Command("go", "run", ".")
	cmd.Env = append(cmd.Environ(), "SSH_ORIGINAL_COMMAND=rm -rf /")
	out, err = cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected non-zero exit for invalid SSH_ORIGINAL_COMMAND, got output: %s", out)
	}
	if !strings.Contains(string(out), "Host preflight could not run:") {
		t.Fatalf("expected sanitized error message, got: %s", out)
	}
}
