package state

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStageDigestMigrationPreservesLegacyArchives(t *testing.T) {
	path := filepath.Join(privateTempDir(t), "controller.sqlite")
	first, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	db := first.db
	now := time.Now()
	if _, err := db.ExecContext(t.Context(), v17DowngradeSQL+`
		DROP TABLE scheduled_archive_replicas; DROP TABLE stage_archive_protection;
		ALTER TABLE stage_archive DROP COLUMN ciphertext_sha256;
		DROP TABLE archive_quarantine_ledger; DROP TABLE pending_recovery_challenge; DROP TABLE latest_recovery_receipt; ALTER TABLE stage_archive DROP COLUMN retention_scope; DROP TABLE automatic_update; DROP TABLE schedule_pause; DROP TABLE webhook_cursor; PRAGMA user_version = 4;
		INSERT INTO stage_archive(stage_id,status,started_at,finished_at) VALUES ('legacy','sealed',?,?)
	`, now.UTC().Format(time.RFC3339Nano), now.UTC().Format(time.RFC3339Nano)); err != nil {
		if closeErr := first.Close(); closeErr != nil {
			t.Error(closeErr)
		}
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	s := openTestStore(t, path)
	old, err := s.StageArchive(t.Context(), "legacy")
	if err != nil || old == nil || old.Status != "sealed" || old.CiphertextSHA256 != "" {
		t.Fatalf("legacy state changed: %+v %v", old, err)
	}
	if err := s.ReserveStageArchive(t.Context(), "fresh", now); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishStageArchive(t.Context(), "fresh", "not-a-digest", now); err == nil {
		t.Fatal("invalid digest nonetheless sealed the archive")
	}
	digest := strings.Repeat("f", 64)
	if err := s.FinishStageArchive(t.Context(), "fresh", digest, now); err != nil {
		t.Fatal(err)
	}
	got, err := s.StageArchiveHistory(t.Context())
	if err != nil || len(got) != 2 || got[0].ID != "fresh" || got[0].CiphertextSHA256 != digest || got[1].CiphertextSHA256 != "" {
		t.Fatalf("bad history after schema upgrade: %+v %v", got, err)
	}
}
