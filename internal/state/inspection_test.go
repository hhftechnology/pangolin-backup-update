package state

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInspectOfflineDoesNotCreateDatabaseOrDirectory(t *testing.T) {
	t.Parallel()
	root := privateTempDir(t)
	dir := filepath.Join(root, "uninitialized")
	path := filepath.Join(dir, "controller.sqlite")
	if err := InspectOffline(t.Context(), path); err == nil {
		t.Fatal("missing controller passed inspection")
	}
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("inspection created the state directory: %v", err)
	}
}

func TestInspectOfflineRejectsMigrationAndSidecarsWithoutWriting(t *testing.T) {
	t.Parallel()
	path := filepath.Join(privateTempDir(t), "controller.sqlite")
	s := openTestStore(t, path)
	if err := InspectOffline(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(t.Context(), "PRAGMA user_version = 16"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := InspectOffline(t.Context(), path); err == nil || !strings.Contains(err.Error(), "requires migration") {
		t.Fatalf("expected explicit migration diagnosis, got %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("inspection changed the database: %v", err)
	}
	if _, err := os.Lstat(path + ".v16.bak"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("inspection created a migration backup: %v", err)
	}
	journal := path + "-wal"
	if err := os.WriteFile(journal, []byte("pending"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := InspectOffline(t.Context(), path); err == nil || !strings.Contains(err.Error(), "sidecar") {
		t.Fatalf("expected sidecar hold, got %v", err)
	}
	if content, err := os.ReadFile(journal); err != nil || string(content) != "pending" {
		t.Fatalf("inspection touched the existing sidecar: %v", err)
	}
	if _, err := os.Lstat(path + "-shm"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("inspection created a sidecar: %v", err)
	}
}
