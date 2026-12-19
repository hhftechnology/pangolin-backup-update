//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestArchivePrepareRescueCommand(t *testing.T) {
	b := newCLIHTTPSBundle(t)
	base := []string{"archive", "prepare-rescue", "--archive", b.archive, "--identity-file", b.identity, "--expected-sha256", b.digest}
	run := func(extra ...string) (string, error) {
		var out bytes.Buffer
		err := command(context.Background(), append(append([]string(nil), base...), extra...), &out)
		return out.String(), err
	}
	preview, err := run("--destination", filepath.Join(b.dir, "preview"), "--dry-run")
	var summary struct {
		DryRun              bool
		BundleFiles         int
		DestinationAbsent   bool
		DestinationPrepared bool
	}
	if err != nil || json.Unmarshal([]byte(preview), &summary) != nil || !summary.DryRun || !summary.DestinationAbsent || summary.BundleFiles == 0 {
		t.Fatalf("dry run %q %v", preview, err)
	}
	report, err := run("--destination", filepath.Join(b.dir, "rescue-json"), "--json")
	if err != nil || json.Unmarshal([]byte(report), &summary) != nil || summary.DryRun || !summary.DestinationPrepared {
		t.Fatalf("json preparation %q %v", report, err)
	}
	text, err := run("--destination", filepath.Join(b.dir, "rescue-text"))
	if err != nil || !strings.Contains(text, "No service was started") {
		t.Fatalf("text preparation %q %v", text, err)
	}
	if _, err := run("--destination", filepath.Join(b.dir, "rescue-text")); err == nil {
		t.Fatal("prepared over an existing directory")
	}
	var out bytes.Buffer
	if err := command(context.Background(), []string{"archive", "verify", "--archive", b.archive, "--identity-file", b.identity, "--expected-sha256", strings.Repeat("0", 64)}, &out); err == nil {
		t.Fatal("verify accepted the wrong digest")
	}
}
