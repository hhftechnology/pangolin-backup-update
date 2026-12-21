package state

import (
	"path/filepath"
	"testing"
	"time"
)

func TestReleaseNoticeMigrationDedupAndRollback(t *testing.T) {
	path := filepath.Join(privateTempDir(t), "controller.sqlite")
	prior, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if _, err := prior.db.ExecContext(ctx, v17DowngradeSQL+"DROP TABLE scheduled_archive_replicas; ALTER TABLE automatic_update DROP COLUMN last_notice;"+backupAuditSchema+"DROP TABLE webhook_cursor; ALTER TABLE schedule_pause DROP COLUMN override_time; ALTER TABLE schedule_pause DROP COLUMN override_zone; ALTER TABLE schedule_pause DROP COLUMN override_days; PRAGMA user_version=11; INSERT INTO audit_history(occurred_at,action) VALUES('2026-12-17T00:00:00Z','backup_sealed');"); err != nil {
		t.Fatal(err)
	}
	if err := prior.Close(); err != nil {
		t.Fatal(err)
	}
	s := openTestStore(t, path)
	now := time.Now().UTC()
	complete := func(outcome string, result *AutomaticUpdateSuccess) {
		t.Helper()
		ok, err := s.ReserveAutomaticUpdate(ctx, "1.0.0", now)
		if err != nil || !ok {
			t.Fatalf("reserve: %t %v", ok, err)
		}
		if err := s.FinishAutomaticUpdate(ctx, "1.0.0", now, outcome, result); err != nil {
			t.Fatal(err)
		}
		now = now.Add(AutomaticUpdateCadence)
	}
	observation := &AutomaticUpdateSuccess{Verified: now, Tag: "v2.0.0", Comparison: "update_available"}
	complete(UpdateSucceeded, observation)
	complete(UpdateSucceeded, observation)
	complete(UpdateUnavailable, nil)
	complete(UpdateRateLimited, nil)
	got, err := s.History(ctx, 10)
	if err != nil || len(got) != 3 || got[0].Action != "release_check_unavailable" || got[1].Action != "release_update_available" || got[2].Action != "backup_sealed" {
		t.Fatalf("activity: %+v %v", got, err)
	}
	if _, err := s.db.ExecContext(ctx, "CREATE TRIGGER reject_release_notice BEFORE INSERT ON audit_history BEGIN SELECT RAISE(ABORT,'fixture'); END;"); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.ReserveAutomaticUpdate(ctx, "1.0.0", now); err != nil || !ok {
		t.Fatalf("reserve: %t %v", ok, err)
	}
	if err := s.FinishAutomaticUpdate(ctx, "1.0.0", now, UpdateSucceeded, observation); err == nil {
		t.Fatal("completed when required notice failed")
	}
	record, err := s.AutomaticUpdate(ctx)
	if err != nil || record == nil || record.Outcome != UpdatePending {
		t.Fatalf("outcome did not roll back: %+v %v", record, err)
	}
}
