//go:build linux

package controller

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/hostcheck"
)

func TestStackVars(t *testing.T) {
	if got := stackVars("/srv/stacks/pangolin"); got != "S=/srv/stacks/pangolin P=/srv/stacks N=pangolin\nexport S P N\n" {
		t.Fatalf("vars %q", got)
	}
	if got := stackVars("/srv/x y"); got != stackVars(hostcheck.DefaultStack) {
		t.Fatalf("invalid folder reached the script: %q", got)
	}
}

// runMoveScript runs one of the move's fixed scripts the way moveSSH does,
// without sudo, with a fake docker on PATH.
func runMoveScript(t *testing.T, stack, script string, in []byte) (string, error) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "-euo", "pipefail", "-c", stackVars(stack)+"umask 077\n"+script)
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
	cmd.Stdin = bytes.NewReader(in)
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

func TestMoveScriptsCopyAStackOutsideOpt(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash unavailable")
	}
	from, to := t.TempDir(), t.TempDir()
	src, dst := filepath.Join(from, "pangolin"), filepath.Join(to, "pangolin")
	if !hostcheck.ValidStackPath(src) || !hostcheck.ValidStackPath(dst) {
		t.Skip("temporary folders are not plain paths")
	}
	if err := os.MkdirAll(filepath.Join(src, "config", "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "config", "db", "db.sqlite"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	sum, err := runMoveScript(t, src, backupSource, nil)
	if err != nil || !isRetentionDigest(sum) {
		t.Fatalf("backup %q %v", sum, err)
	}
	archive, err := os.ReadFile(filepath.Join(from, ".pabu-source", "stack.tar"))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := runMoveScript(t, src, readBackup, nil); err != nil || got != strings.TrimSpace(string(archive)) {
		t.Fatalf("read backup: %v", err)
	}
	// The destination receives the same folder path as the source. Point S at
	// a second folder here, as the destination would have it.
	received, err := runMoveScript(t, dst, receiveBackup, archive)
	if err != nil || received != sum {
		t.Fatalf("receive %q %v", received, err)
	}
	if _, err := runMoveScript(t, dst, installBackup, nil); err != nil {
		t.Fatalf("install: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(dst, "config", "db", "db.sqlite")); err != nil || string(data) != "data" {
		t.Fatalf("installed stack: %q %v", data, err)
	}
	if _, err := runMoveScript(t, dst, installBackup, nil); err == nil {
		t.Fatal("installed over an existing stack")
	}
	if _, err := runMoveScript(t, src, backupSource, nil); err == nil {
		t.Fatal("overwrote an earlier source backup")
	}
}
