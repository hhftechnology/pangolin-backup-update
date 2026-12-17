//go:build linux

package controller

import (
	"context"
	"database/sql"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func TestScheduledArchiveSealsAndDoesNotReplayAfterRestart(t *testing.T) {
	root := t.TempDir()
	work := filepath.Join(root, "work")
	vault := filepath.Join(root, "vault")
	source := filepath.Join(root, "source")
	for _, path := range []string{work, vault, filepath.Join(source, "config", "db")} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	writer, err := sql.Open("sqlite", filepath.Join(source, "config", "db", "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := writer.Close(); err != nil {
			t.Error(err)
		}
	}()
	if _, err := writer.ExecContext(t.Context(), "CREATE TABLE observed(value TEXT); INSERT INTO observed VALUES ('committed')"); err != nil {
		t.Fatal(err)
	}
	key, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	opts := StageArchiveOptions{ID: "manual", StageDirectory: work, VaultDirectory: vault,
		SQLiteSourceDirectory: source, Recipient: key.Recipient().String()}
	path := filepath.Join(root, "private", "controller.sqlite")
	db, err := state.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if db == nil {
			return
		}
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	makeSchedule := func(db *state.Store) *BackupSchedule {
		t.Helper()
		schedule, err := NewBackupSchedule(BackupScheduleOptions{LegacyDailyUTC: "02:15"})
		if err != nil {
			t.Fatal(err)
		}
		settings := &settingsEndpoints{origin: inventoryOrigin, db: db}
		archive, err := configureStageArchive(settings, db, opts)
		if err != nil {
			t.Fatal(err)
		}
		if err := schedule.configure(archive); err != nil {
			t.Fatal(err)
		}
		return schedule
	}
	now := time.Date(2026, 12, 17, 2, 15, 0, 0, time.UTC)
	schedule := makeSchedule(db)
	if got := schedule.slotOn(schedule.calendarDay(now.In(time.FixedZone("UTC+05:30", 19800)))); !got.Equal(now) {
		t.Fatalf("expected UTC slot, got %s", got)
	}
	const id = "scheduled-pangolin-20261217"
	if schedule.dueID(now.Add(-time.Second)) != "" ||
		schedule.dueID(now.Add(9*time.Minute)) != id ||
		schedule.dueID(now.Add(10*time.Minute)) != "" {
		t.Fatal("missed or future slots must not be replayed")
	}
	schedule.archive.slot <- struct{}{}
	if done, err := schedule.capture(t.Context(), id, now); err != nil || done {
		t.Fatalf("attempt should defer during manual capture: done=%t err=%v", done, err)
	}
	<-schedule.archive.slot
	if done, err := schedule.capture(t.Context(), id, now); err != nil || !done {
		t.Fatalf("attempt result: done=%t err=%v", done, err)
	}
	entry, err := db.LatestScheduledArchive(t.Context())
	if err != nil || entry == nil || entry.ID != id || entry.Status != "sealed" || len(entry.CiphertextSHA256) != 64 {
		t.Fatalf("sealed scheduled state missing: entry=%+v err=%v", entry, err)
	}
	filename := filepath.Join(vault, id+".age")
	f, err := os.Open(filename)
	if err != nil {
		t.Fatal(err)
	}
	_, verifyErr := backup.VerifyEncrypted(f, backup.DefaultLimits(), key.String())
	closeErr := f.Close()
	if verifyErr != nil || closeErr != nil {
		t.Fatalf("scheduled file did not verify: %v / %v", verifyErr, closeErr)
	}

	if err := os.Rename(filename, filename+".kept"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = nil
	reopened, err := state.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := reopened.Close(); err != nil {
			t.Error(err)
		}
	}()
	schedule = makeSchedule(reopened)
	if done, err := schedule.capture(t.Context(), id, now.Add(time.Minute)); err != nil || !done {
		t.Fatalf("existing slot deduplication failed: done=%t err=%v", done, err)
	}
	if _, err := os.Stat(filename); !os.IsNotExist(err) {
		t.Fatalf("replayed scheduled backup: %v", err)
	}
	const interrupted = "scheduled-pangolin-20261218"
	if err := reopened.ReserveStageArchive(t.Context(), interrupted, now.AddDate(0, 0, 1)); err != nil {
		t.Fatal(err)
	}
	if done, err := schedule.capture(t.Context(), interrupted, now.AddDate(0, 0, 1)); err != nil || !done {
		t.Fatalf("interrupted slot must be left reserved: done=%t err=%v", done, err)
	}
	entry, err = reopened.LatestScheduledArchive(t.Context())
	if err != nil || entry == nil || entry.ID != interrupted || entry.Status != "reserved" {
		t.Fatalf("interrupted scheduled state lost: entry=%+v err=%v", entry, err)
	}
	if _, err := os.Stat(filepath.Join(vault, interrupted+".age")); !os.IsNotExist(err) {
		t.Fatalf("replayed interrupted archive: %v", err)
	}

	// After changing zones the next recorded local date can sort before an
	// existing local date; status still reflects the last reservation.
	const olderLocalDate = "scheduled-pangolin-20261216"
	if err := reopened.ReserveStageArchive(t.Context(), olderLocalDate, now.AddDate(0, 0, 2)); err != nil {
		t.Fatal(err)
	}
	entry, err = reopened.LatestScheduledArchive(t.Context())
	if err != nil || entry == nil || entry.ID != olderLocalDate {
		t.Fatalf("expected latest recorded attempt, not highest local date: entry=%+v err=%v", entry, err)
	}

	run, stop := context.WithCancel(t.Context())
	stop()
	schedule.Run(run)
}

func TestBackupScheduleOffAndProtected(t *testing.T) {
	for _, bad := range []string{"2:15", "24:00", "2:15 PM", "02:15Z"} {
		if schedule, err := NewBackupSchedule(BackupScheduleOptions{LegacyDailyUTC: bad}); err == nil || schedule != nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	const path = "/backup-schedule"
	h, _ := inventoryFixture(t, InventoryOptions{})
	if response := inventoryRequest(t, h, http.MethodGet, path, nil, "", false); response.Code != http.StatusUnauthorized {
		t.Fatalf("schedule status without operator auth: %d", response.Code)
	}
	result := assertDecoded[map[string]bool](t, inventoryRequest(t, h, http.MethodGet, path, nil, "", true), http.StatusOK)
	if enabled, ok := result["enabled"]; !ok || enabled {
		t.Fatalf("default backup scheduling not off: %v", result)
	}
}
