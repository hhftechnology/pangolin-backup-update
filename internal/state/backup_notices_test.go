package state

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBackupNoticesSurviveVersionSixMigrationAndRestart(t *testing.T) {
	path := filepath.Join(privateTempDir(t), "controller.sqlite")
	v6, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	start := time.Date(2026, 12, 17, 2, 15, 0, 0, time.UTC)
	if _, err := v6.db.ExecContext(ctx, v17DowngradeSQL+`
	 DROP TABLE audit_history;
	 CREATE TABLE audit_history (
	  id INTEGER PRIMARY KEY AUTOINCREMENT, occurred_at TEXT NOT NULL,
	  action TEXT NOT NULL CHECK(action IN ('settings_updated','host_added','host_updated','host_deleted','domain_added','domain_updated','domain_deleted'))
	 ) STRICT;
	 INSERT INTO audit_history VALUES (41, '2026-12-16T00:00:00Z', 'host_added');
	 INSERT INTO stage_archive(stage_id, status, started_at, finished_at) VALUES ('old-sealed','sealed',?,?);
	 DROP TABLE scheduled_archive_replicas; DROP TABLE archive_quarantine_ledger; DROP TABLE pending_recovery_challenge; DROP TABLE latest_recovery_receipt; ALTER TABLE stage_archive DROP COLUMN retention_scope; DROP TABLE automatic_update; DROP TABLE schedule_pause; DROP TABLE webhook_cursor; PRAGMA user_version = 6;
	`, start.Format(time.RFC3339), start.Format(time.RFC3339)); err != nil {
		t.Error(err)
	}
	if err := v6.Close(); err != nil {
		t.Fatal(err)
	}
	first, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	actions := []struct{ id, digest, action string }{
		{"private-manual-alpha", strings.Repeat("a", 64), "backup_sealed"},
		{"private-manual-beta", "", "backup_unconfirmed"},
		{"scheduled-pangolin-20261217", strings.Repeat("b", 64), "scheduled_backup_sealed"},
		{"scheduled-pangolin-20261218", "", "scheduled_backup_unconfirmed"},
	}
	for i, job := range actions {
		at := start.Add(time.Duration(i+1) * time.Minute)
		if err := first.ReserveStageArchive(ctx, job.id, start); err != nil {
			t.Fatal(err)
		}
		if err := first.FinishStageArchive(ctx, job.id, job.digest, at); err != nil {
			t.Fatal(err)
		}
		if err := first.FinishStageArchive(ctx, job.id, job.digest, at); err == nil {
			t.Fatal("duplicate completion accepted")
		}
	}
	if err := first.ReserveStageArchive(ctx, "interrupted-without-outcome", start); err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	reopened := openTestStore(t, path)
	items, err := reopened.History(ctx, 10)
	if err != nil || len(items) != 5 {
		t.Fatalf("history=%+v err=%v", items, err)
	}
	for i, job := range actions {
		item := items[len(actions)-i-1]
		wantAt := start.Add(time.Duration(i+1) * time.Minute).Format(time.RFC3339Nano)
		if item.Action != job.action || item.At != wantAt || item.ID != int64(42+i) {
			t.Fatalf("notice=%+v, want %s at %s", item, job.action, wantAt)
		}
	}
	if items[4].ID != 41 || items[4].Action != "host_added" {
		t.Fatalf("lost pre-upgrade activity: %+v", items[4])
	}
}

func TestBackupOutcomeAndNoticeRollBackTogether(t *testing.T) {
	s := openTestStore(t, filepath.Join(privateTempDir(t), "controller.sqlite"))
	ctx := t.Context()
	start := time.Now()
	const id = "fixture"
	if err := s.ReserveStageArchive(ctx, id, start); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `
	 CREATE TRIGGER reject_backup_notice BEFORE INSERT ON audit_history
	 BEGIN SELECT RAISE(ABORT, 'forced notice failure'); END;
	`); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishStageArchive(ctx, id, strings.Repeat("a", 64), start.Add(time.Second)); err == nil {
		t.Fatal("successfully reported completion without notice")
	}
	got, err := s.StageArchive(ctx, id)
	if err != nil || got == nil || got.Status != "reserved" || got.FinishedAt != nil || got.CiphertextSHA256 != "" {
		t.Fatalf("completion was not rolled back: %+v, %v", got, err)
	}
	entries, err := s.History(ctx, 10)
	if err != nil || len(entries) != 0 {
		t.Fatalf("notice escaped transaction: %+v, %v", entries, err)
	}
}
