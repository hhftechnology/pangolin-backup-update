package state

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestCadenceMigrationAndRevisionProtectReservations(t *testing.T) {
	ctx := t.Context()
	name := filepath.Join(privateTempDir(t), "schedule.sqlite")
	prior := openTestStore(t, name)
	at := time.Unix(1800000000, 0)
	if _, err := prior.SetSchedulePause(ctx, 0, true, at.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := prior.SetSchedulePause(ctx, 1, false, at.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := prior.db.ExecContext(ctx, v17DowngradeSQL+`
	 DROP TABLE scheduled_archive_replicas; ALTER TABLE schedule_pause DROP COLUMN override_time;
	 ALTER TABLE schedule_pause DROP COLUMN override_zone;
	 ALTER TABLE schedule_pause DROP COLUMN override_days;
	 PRAGMA user_version = 13;
	`); err != nil {
		t.Fatal(err)
	}
	// This store does not carry in-memory schedule decisions, but re-open the
	// same database to exercise migration of a durable v13 schedule row.
	store := openTestStore(t, name)
	base, err := store.ScheduleControl(ctx)
	if err != nil || base.Revision != 2 || base.Paused || base.Cadence != nil {
		t.Fatalf("legacy schedule not preserved: %+v, %v", base, err)
	}
	wanted := ScheduleCadence{Time: "07:30", Timezone: "Asia/Kolkata", Weekdays: "Monday,Friday"}
	edited, err := store.SetScheduleCadence(ctx, 2, wanted, at)
	if err != nil || edited.Revision != 3 || edited.Paused {
		t.Fatalf("could not edit: %+v, %v", edited, err)
	}
	if _, err := store.SetScheduleCadence(ctx, 2, wanted, at); !errors.Is(err, ErrSchedulePauseChanged) {
		t.Fatalf("stale edit allowed: %v", err)
	}
	if _, err := store.SetSchedulePause(ctx, 2, true, at); !errors.Is(err, ErrSchedulePauseChanged) {
		t.Fatalf("stale pause allowed: %v", err)
	}
	if got, err := store.SetScheduleCadence(ctx, 3, wanted, at.Add(time.Hour)); err != nil || got.Revision != 3 {
		t.Fatalf("unchanged cadence changed cutoff: %+v, %v", got, err)
	}
	restarted := openTestStore(t, name)
	saved, err := restarted.ScheduleControl(ctx)
	if err != nil || saved.Cadence == nil || *saved.Cadence != wanted {
		t.Fatalf("changed cadence did not survive restart: %+v, %v", saved, err)
	}
	const id = "scheduled-pangolin-20261218"
	if done, err := restarted.ReserveScheduledAtRevision(ctx, id, at.Add(time.Minute), at.Add(time.Minute), "", 2); err != nil || done {
		t.Fatalf("stale scheduling snapshot reserved a run: %t %v", done, err)
	}
	if done, err := restarted.ReserveScheduledAtRevision(ctx, id, at.Add(time.Minute), at, "", 3); err != nil || done {
		t.Fatalf("old or equal slot was backfilled: %t %v", done, err)
	}
	if done, err := restarted.ReserveScheduledAtRevision(ctx, id, at.Add(time.Minute), at.Add(time.Minute), "", 3); err != nil || !done {
		t.Fatalf("next slot failed: %t %v", done, err)
	}
	if done, err := restarted.ReserveScheduledAtRevision(ctx, id, at.Add(time.Minute), at.Add(time.Minute), "", 3); err != nil || done {
		t.Fatalf("slot replayed: %t %v", done, err)
	}
}
