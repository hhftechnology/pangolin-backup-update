//go:build linux

package controller

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestArchivePreflightReasons(t *testing.T) {
	opts, db, settings := stageArchiveBase(t)
	archive, err := configureStageArchive(settings, db, opts)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	reason := func() string {
		t.Helper()
		out := archive.archivePreflight(ctx)
		if out.State == "reviewed" {
			return "reviewed"
		}
		return out.Reason
	}
	if got := reason(); got != "sqlite-unavailable" {
		t.Fatalf("empty SQLite source: %q", got)
	}
	source := filepath.Join(opts.SQLiteSourceDirectory, "config", "db", "db.sqlite")
	if err := os.MkdirAll(filepath.Dir(source), 0700); err != nil {
		t.Fatal(err)
	}
	sqlite, err := sql.Open("sqlite", source)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sqlite.ExecContext(ctx, "CREATE TABLE routes (name TEXT)"); err != nil {
		t.Fatal(err)
	}
	if err := sqlite.Close(); err != nil {
		t.Fatal(err)
	}
	if got := reason(); got != "stage-invalid" {
		t.Fatalf("empty recovery bundle stage: %q", got)
	}
	for name, body := range map[string]string{"compose.yaml": "services: {}\n", "config/config.yml": "app: {}\n"} {
		path := filepath.Join(opts.StackStageDirectory, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-48 * time.Hour)
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-48 * time.Hour)
	for _, dir := range []string{filepath.Join(opts.StackStageDirectory, "config"), opts.StackStageDirectory} {
		if err := os.Chtimes(dir, old, old); err != nil {
			t.Fatal(err)
		}
	}
	archive.stackMaxAge = time.Hour
	out := archive.archivePreflight(ctx)
	if out.State != "reviewed" || !out.StackStageStale || out.StackUpdatedAt == nil || out.PreparedEntries == 0 {
		t.Fatalf("prepared bundle not reviewed as stale: %+v", out)
	}
	archive.maxBytes = 1
	if got := reason(); got != "sqlite-unavailable" && got != "stage-invalid" {
		t.Fatalf("oversized stage: %q", got)
	}
	archive.maxBytes = 0

	if err := os.WriteFile(filepath.Join(opts.VaultDirectory, out.StageID+".age"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := reason(); got != "destination-exists" {
		t.Fatalf("occupied vault name: %q", got)
	}
	if err := os.Remove(filepath.Join(opts.VaultDirectory, out.StageID+".age")); err != nil {
		t.Fatal(err)
	}
	if err := db.ReserveStageArchive(ctx, out.StageID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := reason(); got != "attempt-exists" {
		t.Fatalf("reserved attempt: %q", got)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if got := reason(); got != "status-unavailable" {
		t.Fatalf("closed store: %q", got)
	}
	archive.config.ID = ""
	if out := archive.archivePreflight(ctx); out.State != "off" {
		t.Fatalf("disabled archive: %+v", out)
	}
}

func TestArchivePreflightNeedsItsDirectories(t *testing.T) {
	opts, db, settings := stageArchiveBase(t)
	archive, err := configureStageArchive(settings, db, opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(opts.StageDirectory, 0755); err != nil {
		t.Fatal(err)
	}
	if out := archive.archivePreflight(t.Context()); out.Reason != "directory-unavailable" {
		t.Fatalf("shared stage directory: %+v", out)
	}
}
