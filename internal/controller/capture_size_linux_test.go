//go:build linux

package controller

import (
	"database/sql"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

// sqliteSourceOver makes a Pangolin SQLite source whose database is larger
// than 1 MiB.
func sqliteSourceOver(t *testing.T, root string) string {
	t.Helper()
	source := filepath.Join(root, "source")
	if err := os.MkdirAll(filepath.Join(source, "config", "db"), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(source, "config", "db", "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), "CREATE TABLE padding(value BLOB); INSERT INTO padding VALUES (zeroblob(1200000))"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return source
}

func sizeLimitArchive(t *testing.T) (root, work, vault, recipient string) {
	t.Helper()
	root = t.TempDir()
	work, vault = filepath.Join(root, "work"), filepath.Join(root, "vault")
	for _, dir := range []string{work, vault} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	key, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	return root, work, vault, key.Recipient().String()
}

// F03: the audit's own path. A Pangolin SQLite database over the configured
// limit was refused as "unknown"; it is size_limit, and the database
// capture follows PABU_MAX_ARCHIVE_MB instead of a fixed 64 MiB.
func TestManualSQLiteCaptureOverLimitIsSizeLimit(t *testing.T) {
	root, work, vault, recipient := sizeLimitArchive(t)
	source := sqliteSourceOver(t, root)
	h, endpoints := inventoryFixture(t, InventoryOptions{StageArchive: StageArchiveOptions{
		ID: "manual", StageDirectory: work, VaultDirectory: vault, SQLiteSourceDirectory: source, Recipient: recipient, MaxArchiveMB: "1",
	}})
	response := inventoryRequest(t, h, http.MethodPost, stageArchivePath, nil, inventoryOrigin, true)
	if response.Code != http.StatusBadGateway || !strings.Contains(response.Body.String(), `"reason":"size_limit"`) ||
		!strings.Contains(response.Body.String(), "1 MiB archive size limit") {
		t.Fatalf("%d %s", response.Code, response.Body)
	}
	if items, _ := os.ReadDir(vault); len(items) != 0 {
		t.Fatalf("vault holds %v", items)
	}
	id, err := endpoints.archive.currentManualStageID(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if attempt, _ := endpoints.archive.db.StageArchive(t.Context(), id); attempt != nil && attempt.Failure != "" && attempt.Failure != "size_limit" {
		t.Fatalf("attempt %+v", attempt)
	}
}

// F03/N01: a scheduled capture over the limit records size_limit as the
// attempt's reason and as the subject of its scheduled_backup_unconfirmed
// event, which the notification worker sends.
func TestScheduledCaptureSizeLimit(t *testing.T) {
	root, work, vault, recipient := sizeLimitArchive(t)
	source := sqliteSourceOver(t, root)
	db, err := state.Open(filepath.Join(root, "private", "controller.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	schedule, err := NewBackupSchedule(BackupScheduleOptions{LegacyDailyUTC: "02:15"})
	if err != nil {
		t.Fatal(err)
	}
	archive, err := configureStageArchive(&settingsEndpoints{origin: inventoryOrigin, db: db}, db, StageArchiveOptions{
		ID: "manual", StageDirectory: work, VaultDirectory: vault, SQLiteSourceDirectory: source, Recipient: recipient,
		MaxArchiveMB: "1", RetentionScopeID: "scheduled-size",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := schedule.configure(archive); err != nil {
		t.Fatal(err)
	}
	const id = "scheduled-pangolin-20261217"
	if done, err := schedule.capture(t.Context(), id, time.Date(2026, 12, 17, 2, 15, 0, 0, time.UTC)); !done || err == nil {
		t.Fatalf("oversized scheduled capture: done=%t err=%v", done, err)
	}
	attempt, err := db.StageArchive(t.Context(), id)
	if err != nil || attempt == nil || attempt.Status != "unconfirmed" || attempt.Failure != "size_limit" {
		t.Fatalf("attempt %+v %v", attempt, err)
	}
	if items, _ := os.ReadDir(vault); len(items) != 0 {
		t.Fatalf("vault holds %v", items)
	}
	history, err := db.History(t.Context(), 20)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range history {
		found = found || (e.Action == "scheduled_backup_unconfirmed" && e.Subject == "size_limit")
	}
	if !found {
		t.Fatalf("no size_limit event in %+v", history)
	}
}
