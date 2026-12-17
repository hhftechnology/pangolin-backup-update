package state

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestSchedulePauseSurvivesRestartAndNeverBackfills(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private", "state.sqlite")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	}()
	ctx := t.Context()
	slot := time.Date(2026, time.December, 17, 20, 0, 0, 0, time.UTC)
	id := "scheduled-pangolin-20261217"
	initial, err := s.SchedulePause(ctx)
	if err != nil || initial != (SchedulePause{}) {
		t.Fatalf("unexpected default: %+v %v", initial, err)
	}
	paused, err := s.SetSchedulePause(ctx, initial.Revision, true, slot.Add(-time.Minute))
	if err != nil || paused != (SchedulePause{Paused: true, Revision: 1}) {
		t.Fatalf("pause: %+v %v", paused, err)
	}
	if _, err := s.SetSchedulePause(ctx, 0, false, slot); !errors.Is(err, ErrSchedulePauseChanged) {
		t.Fatalf("stale operator revision was accepted: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	control, err := s.SchedulePause(ctx)
	if err != nil || control != paused {
		t.Fatalf("pause did not survive a restart: %+v %v", control, err)
	}
	if got, err := s.ReserveScheduledArchive(ctx, id, slot, slot, ""); got || err != nil {
		t.Fatalf("paused schedule accepted a reservation: %t %v", got, err)
	}
	if row, err := s.StageArchive(ctx, id); row != nil || err != nil {
		t.Fatalf("a skipped slot wrote a ledger row: %+v %v", row, err)
	}
	if err := s.ReserveScopedStageArchive(ctx, "manual", slot, ""); err != nil {
		t.Fatalf("pause interfered with a manual backup: %v", err)
	}
	resume := slot.Add(time.Minute)
	open, err := s.SetSchedulePause(ctx, paused.Revision, false, resume)
	if err != nil || open != (SchedulePause{Revision: 2}) {
		t.Fatalf("resume: %+v %v", open, err)
	}
	if repeated, err := s.SetSchedulePause(ctx, open.Revision, false, resume.AddDate(0, 0, 2)); err != nil || repeated != open {
		t.Fatalf("idempotent save changed the revision: %+v %v", repeated, err)
	}
	if got, err := s.ReserveScheduledArchive(ctx, id, resume, slot, ""); got || err != nil {
		t.Fatalf("resume backfilled the previous slot: %t %v", got, err)
	}
	next := slot.AddDate(0, 0, 1)
	id = "scheduled-pangolin-20261218"
	if got, err := s.ReserveScheduledArchive(ctx, id, next, next, ""); !got || err != nil {
		t.Fatalf("next slot was not reserved: %t %v", got, err)
	}
	if _, err := s.SetSchedulePause(ctx, open.Revision, true, next); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishStageArchive(ctx, id, "", next); err != nil {
		t.Fatalf("pause canceled an in-flight attempt: %v", err)
	}
}
