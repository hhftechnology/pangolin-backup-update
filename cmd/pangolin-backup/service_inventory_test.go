package main

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/serviceinventory"
)

func TestServiceInventoryCommandRequiresExplicitScopeAndPrivateBoundedManifest(t *testing.T) {
	for _, args := range [][]string{
		{"service-inventory"},
		{"service-inventory", "--manifest", "manifest.json"},
		{"service-inventory", "--local-docker"},
		{"service-inventory", "--local-docker=false", "--manifest", "manifest.json"},
		{"service-inventory", "--local-docker", "--manifest", "manifest.json", "unrelated"},
		{"service-inventory", "--local-docker", "--host", "tcp://remote", "--manifest", "manifest.json"},
	} {
		if err := command(t.Context(), args, io.Discard); err == nil || !strings.Contains(err.Error(), "--local-docker --manifest") {
			t.Fatalf("unexpected command result: %v", err)
		}
	}
	if runtime.GOOS != "linux" {
		return
	}
	name := filepath.Join(t.TempDir(), "manifest.json")
	args := []string{"service-inventory", "--local-docker", "--manifest", name}
	if err := os.WriteFile(name, []byte(`{"containers":["pangolin"]}`), 0644); err != nil {
		t.Fatal(err)
	}
	if err := command(t.Context(), args, io.Discard); err == nil || !strings.Contains(err.Error(), "private inputs") {
		t.Fatalf("manifest could be read by other users: %v", err)
	}
	if err := os.Chmod(name, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(strings.Repeat(" ", serviceinventory.MaxManifestBytes+1)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := command(t.Context(), args, io.Discard); err == nil || !strings.Contains(err.Error(), "size limit") {
		t.Fatalf("oversized manifest was accepted: %v", err)
	}
}
