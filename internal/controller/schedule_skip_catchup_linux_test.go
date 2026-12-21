//go:build linux

package controller

import (
	"testing"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func TestScheduledCaptureRecordsWhyASlotWasSkipped(t *testing.T) {
	s, db := configuredSchedule(t, BackupScheduleOptions{Time: "02:15", Timezone: "UTC"})
	ctx := t.Context()
	control, err := db.ScheduleControl(ctx)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 19, 2, 20, 0, 0, time.UTC)
	done, err := s.captureAt(ctx, "scheduled-pangolin-20261219", now, control.Revision+5)
	if !done || err != nil {
		t.Fatalf("skipped slot: %v %v", done, err)
	}
	if s.lastSkipReason != string(state.ScheduleSkipRevision) {
		t.Fatalf("skip reason %q", s.lastSkipReason)
	}
	page, _, err := db.HistoryPage(ctx, 0, "", 20)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range page {
		found = found || item.Action == "scheduled_backup_skipped"
	}
	if !found {
		t.Fatal("skipped slot was not audited")
	}
}

func TestCatchUpOffersTheMissedSlot(t *testing.T) {
	s, db := configuredSchedule(t, BackupScheduleOptions{Time: "02:15", Timezone: "UTC", CatchUp: true})
	ctx := t.Context()
	control, err := db.ScheduleControl(ctx)
	if err != nil {
		t.Fatal(err)
	}
	slot := time.Date(2026, 12, 19, 2, 15, 0, 0, time.UTC)
	control.Cadence = &state.ScheduleCadence{Time: "02:15", Timezone: "UTC"}
	control.ChangedAtMS = slot.Add(-48 * time.Hour).UnixMilli()
	if id := s.nextAttemptID(ctx, slot.Add(3*time.Hour), control); id != "scheduled-pangolin-20261219" {
		t.Fatalf("catch-up offered %q", id)
	}
	control.ChangedAtMS = slot.Add(time.Hour).UnixMilli()
	if id := s.nextAttemptID(ctx, slot.Add(3*time.Hour), control); id != "" {
		t.Fatalf("catch-up before the cutoff offered %q", id)
	}
}
