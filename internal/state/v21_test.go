package state

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFailedAttemptsRecordTheirReason(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(privateTempDir(t), "state.sqlite")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, id := range []string{"failed", "sealed", "bad", "scheduled-pangolin-20261224"} {
		if err := s.ReserveStageArchive(ctx, id, now); err != nil {
			t.Fatal(err)
		}
	}
	digest := strings.Repeat("a", 64)
	for name, bad := range map[string]func() error{
		"unknown reason":      func() error { return s.FinishStageArchiveResult(ctx, "bad", "", false, "tar broke", now) },
		"reason with digest":  func() error { return s.FinishStageArchiveResult(ctx, "bad", digest, false, "timeout", now) },
		"reason with warning": func() error { return s.FinishStageArchiveResult(ctx, "bad", digest, true, "seal", now) },
	} {
		if bad() == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if err := s.FinishStageArchiveResult(ctx, "failed", "", false, "stack_files", now); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishStageArchiveResult(ctx, "scheduled-pangolin-20261224", "", false, "timeout", now); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishStageArchiveResult(ctx, "sealed", digest, false, "", now); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"failed": "stack_files", "sealed": "", "scheduled-pangolin-20261224": "timeout"} {
		got, err := s.StageArchive(ctx, id)
		if err != nil || got.Failure != want {
			t.Fatalf("%s: %+v %v", id, got, err)
		}
	}
	history, err := s.History(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	subjects := map[string]string{}
	for _, e := range history {
		subjects[e.Action] = e.Subject
	}
	if subjects["backup_unconfirmed"] != "stack_files" || subjects["scheduled_backup_unconfirmed"] != "timeout" || subjects["backup_sealed"] != "" {
		t.Fatalf("audit subjects %v", subjects)
	}
	// A v20 database gains the column, and existing attempts keep no reason.
	if _, err := s.db.ExecContext(ctx, "ALTER TABLE stage_archive DROP COLUMN failure; PRAGMA user_version = 20"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openTestStore(t, path)
	if got, err := s.StageArchive(ctx, "failed"); err != nil || got.Failure != "" || got.Status != "unconfirmed" {
		t.Fatalf("migrated attempt %+v %v", got, err)
	}
	if _, err := s.db.ExecContext(ctx, "UPDATE stage_archive SET failure='made up' WHERE stage_id='failed'"); err == nil {
		t.Fatal("the schema accepted an unknown reason")
	}
}
