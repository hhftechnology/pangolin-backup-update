package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadCredential(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	file := filepath.Join(dir, "operator")
	want := strings.Repeat("a", 48)
	if err := os.WriteFile(file, []byte(want+"\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := readCredential(file)
	if err != nil || got != want {
		t.Fatalf("unexpected read result: %v", err)
	}
	for _, rejected := range []string{dir, filepath.Join(dir, "missing")} {
		if _, err := readCredential(rejected); err == nil {
			t.Fatal("accepted a missing or nonregular file")
		}
	}
}

func TestConfigBlocksInvalidValuesBeforeListening(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "operator")
	if err := os.WriteFile(file, []byte(strings.Repeat("b", 48)), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PABU_PROJECT", "pangolin")
	t.Setenv("PABU_LISTEN", "127.0.0.1:8080")
	t.Setenv("PABU_BACKUP_DIRECTORY", "/data/backups")
	t.Setenv("PABU_OPERATOR_TOKEN_FILE", file)
	t.Setenv("PABU_UI_DIRECTORY", dir)
	t.Setenv("PABU_STATE_PATH", filepath.Join(dir, "state", "controller.sqlite"))

	for _, tc := range []struct{ name, value, message string }{
		{"PABU_LISTEN", "localhost:0", "nonzero port"},
		{"PABU_PROJECT", "UNSAFE", "lowercase Compose"},
		{"PABU_BACKUP_DIRECTORY", "/", "absolute subdirectory"},
		{"PABU_BACKUP_DIRECTORY", "/data/../etc", "absolute subdirectory"},
		{"PABU_OPERATOR_TOKEN_FILE", dir, "regular file"},
		{"PABU_UI_DIRECTORY", filepath.Join(dir, "missing"), "open the UI build directory"},
	} {
		t.Run(tc.name+"/"+tc.message, func(t *testing.T) {
			t.Setenv(tc.name, tc.value)
			if err := run(context.Background()); err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("want refusal containing %q, got %v", tc.message, err)
			}
		})
	}
	if err := run(context.Background()); err == nil || !strings.Contains(err.Error(), "missing index.html") {
		t.Fatalf("want missing UI refusal, got %v", err)
	}
}
