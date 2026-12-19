package state

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestManualStageAllocationAndRescueJobs(t *testing.T) {
	s := openTestStore(t, filepath.Join(privateTempDir(t), "manual.sqlite"))
	ctx := t.Context()
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	if id, err := s.ActiveManualStageID(ctx, ""); err != nil || id != "" {
		t.Fatalf("no enrollment: %q %v", id, err)
	}
	if _, err := s.AllocateManualStageID(ctx, "scheduled-pangolin-20261219", now); err == nil {
		t.Error("allocated from a scheduled ID")
	}
	// An unused base ID is handed back without allocating a new one.
	if id, err := s.AllocateManualStageID(ctx, "manual", now); err != nil || id != "manual" {
		t.Fatalf("unused base: %q %v", id, err)
	}
	if err := s.ReserveStageArchive(ctx, "manual", now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AllocateManualStageID(ctx, "manual", now); err == nil || !strings.Contains(err.Error(), "still running") {
		t.Fatalf("allocated while a backup runs: %v", err)
	}
	if err := s.FinishStageArchive(ctx, "manual", strings.Repeat("a", 64), now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `CREATE TRIGGER no_stage_save BEFORE INSERT ON manual_stage_control BEGIN SELECT RAISE(ABORT, 'write refused'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AllocateManualStageID(ctx, "manual", now); err == nil || !strings.Contains(err.Error(), "write refused") {
		t.Fatalf("allocation ignored a failed save: %v", err)
	}
	if _, err := s.db.ExecContext(ctx, "DROP TRIGGER no_stage_save"); err != nil {
		t.Fatal(err)
	}
	next, err := s.AllocateManualStageID(ctx, "manual", now)
	if err != nil || next != "manual-manual-20261219-100000" {
		t.Fatalf("allocated %q %v", next, err)
	}
	if active, err := s.ActiveManualStageID(ctx, "manual"); err != nil || active != next {
		t.Fatalf("active %q %v", active, err)
	}
	// A second allocation in the same second gets a numbered suffix.
	if err := s.ReserveStageArchive(ctx, next, now); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishStageArchive(ctx, next, strings.Repeat("b", 64), now); err != nil {
		t.Fatal(err)
	}
	if again, err := s.AllocateManualStageID(ctx, "manual", now); err != nil || again != next+"-2" {
		t.Fatalf("second allocation %q %v", again, err)
	}

	job := RescueJobRecord{BackupID: "manual", CiphertextSHA256: strings.Repeat("a", 64), JobID: "job-1",
		DestinationID: "recovery", Profile: "with-crowdsec", ReviewSHA256: strings.Repeat("c", 64)}
	bad := job
	bad.Profile = "other"
	if err := s.SaveRescueJob(ctx, bad, now); err == nil {
		t.Error("saved a job with an unknown profile")
	}
	if err := s.SaveRescueJob(ctx, job, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.ReadRescueJob(ctx, "Bad ID", job.CiphertextSHA256); got != nil || err != nil {
		t.Fatalf("read with a bad ID: %+v %v", got, err)
	}
	if err := s.DeleteRescueJob(ctx, "Bad ID", job.CiphertextSHA256, ""); err == nil {
		t.Error("deleted with a bad ID")
	}
	if _, err := s.db.ExecContext(ctx, `CREATE TRIGGER no_job_save BEFORE UPDATE ON rescue_jobs BEGIN SELECT RAISE(ABORT, 'write refused'); END`); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveRescueJob(ctx, job, now); err == nil {
		t.Error("job save ignored a failed write")
	}
	if err := s.RetireMissingArchive(ctx, "Bad ID", strings.Repeat("a", 64), strings.Repeat("a", 64), now); err == nil {
		t.Error("retired a bad archive ID")
	}
}
