//go:build linux

package backup

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestPublishRestoreKeepsCompetingEmptyDirectory(t *testing.T) {
	parent := t.TempDir()
	stage := filepath.Join(parent, "stage")
	destination := filepath.Join(parent, "destination")
	if err := os.Mkdir(stage, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, "fixture"), []byte("staged"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(destination, 0700); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(destination)
	if err != nil {
		t.Fatal(err)
	}
	if err := publishRestore(stage, destination); !errors.Is(err, os.ErrExist) {
		t.Fatalf("wanted atomic collision refusal, got %v", err)
	}
	after, err := os.Stat(destination)
	if err != nil || !os.SameFile(info, after) {
		t.Fatal("competing destination was replaced")
	}
	if _, err := os.Stat(filepath.Join(stage, "fixture")); err != nil {
		t.Fatal("staging data was moved despite collision")
	}
}
