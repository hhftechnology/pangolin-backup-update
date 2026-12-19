//go:build linux

package controller

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func configuredSchedule(t *testing.T, options BackupScheduleOptions) (*BackupSchedule, *state.Store) {
	t.Helper()
	opts, db, settings := stageArchiveBase(t)
	opts.RetentionScopeID = "schedule-retry"
	archive, err := configureStageArchive(settings, db, opts)
	if err != nil {
		t.Fatal(err)
	}
	schedule, err := NewBackupSchedule(options)
	if err != nil {
		t.Fatal(err)
	}
	if err := schedule.configure(archive); err != nil {
		t.Fatal(err)
	}
	return schedule, db
}

func TestScheduledRetriesUseNumberedAttempts(t *testing.T) {
	s, db := configuredSchedule(t, BackupScheduleOptions{Time: "02:15", Timezone: "UTC", MaxRetries: 2})
	ctx := t.Context()
	now := time.Date(2026, 12, 19, 2, 20, 0, 0, time.UTC)
	slot := time.Date(2026, 12, 19, 2, 15, 0, 0, time.UTC)
	control, err := db.ScheduleControl(ctx)
	if err != nil {
		t.Fatal(err)
	}
	const base = "scheduled-pangolin-20261219"
	if id := s.nextAttemptID(ctx, now, control); id != base {
		t.Fatalf("first attempt %q", id)
	}
	fail := func(id string) {
		t.Helper()
		ok, _, err := db.ReserveScheduledDetailed(ctx, id, now, slot, s.archive.scope, control.Revision)
		if err != nil || !ok {
			t.Fatalf("reserve %s: %v %v", id, ok, err)
		}
		if id2 := s.nextAttemptID(ctx, now, control); id2 != "" {
			t.Fatalf("attempt %q offered while %s is running", id2, id)
		}
		if err := db.FinishStageArchive(ctx, id, "", now); err != nil {
			t.Fatal(err)
		}
	}
	fail(base)
	if id := s.nextAttemptID(ctx, now, control); id != base+"-r2" {
		t.Fatalf("second attempt %q", id)
	}
	fail(base + "-r2")
	if id := s.nextAttemptID(ctx, now, control); id != base+"-r3" {
		t.Fatalf("third attempt %q", id)
	}
	fail(base + "-r3")
	if id := s.nextAttemptID(ctx, now, control); id != "" {
		t.Fatalf("retried past the limit: %q", id)
	}
	if id := s.nextAttemptID(ctx, now.Add(-time.Hour), control); id != "" {
		t.Fatalf("attempt offered before the slot: %q", id)
	}

	noRetry, _ := configuredSchedule(t, BackupScheduleOptions{Time: "02:15", Timezone: "UTC"})
	if id := noRetry.nextAttemptID(ctx, now, control); id != base {
		t.Fatalf("schedule without retries offered %q", id)
	}
}

func TestScheduledCaptureRejectsBadIDsAndBusySlots(t *testing.T) {
	s, _ := configuredSchedule(t, BackupScheduleOptions{Time: "02:15", Timezone: "UTC"})
	ctx := t.Context()
	if _, err := s.captureAt(ctx, "scheduled-pangolin-2026x219", time.Now(), 0); err == nil {
		t.Fatal("malformed scheduled id accepted")
	}
	s.archive.slot <- struct{}{}
	done, err := s.captureAt(ctx, "scheduled-pangolin-20261219", time.Now(), 0)
	<-s.archive.slot
	if done || err != nil {
		t.Fatalf("busy capture should wait for the next tick: %v %v", done, err)
	}
	if _, err := s.capture(ctx, "manual", time.Now()); err == nil {
		t.Fatal("manual id accepted as a scheduled capture")
	}
}

func TestBackupScheduleOptionChecks(t *testing.T) {
	for name, options := range map[string]BackupScheduleOptions{
		"retries too high":    {Time: "02:15", Timezone: "UTC", MaxRetries: 10},
		"retries negative":    {Time: "02:15", Timezone: "UTC", MaxRetries: -1},
		"freshness too high":  {Time: "02:15", Timezone: "UTC", FreshnessHours: 9000},
		"freshness negative":  {Time: "02:15", Timezone: "UTC", FreshnessHours: -1},
		"replica relative":    {Time: "02:15", Timezone: "UTC", ReplicaDirectory: "secondary", ReplicaMarker: strings.Repeat("a", 64)},
		"replica bad marker":  {Time: "02:15", Timezone: "UTC", ReplicaDirectory: "/srv/secondary", ReplicaMarker: "nope"},
		"weekdays too long":   {Time: "02:15", Timezone: "UTC", Weekdays: strings.Repeat("Monday,", 12)},
		"weekday repeated":    {Time: "02:15", Timezone: "UTC", Weekdays: "Monday, Monday"},
		"weekday and days":    {Time: "02:15", Timezone: "UTC", Weekday: "Monday", Weekdays: "Friday"},
		"legacy with zone":    {LegacyDailyUTC: "02:15", Timezone: "UTC"},
		"implicit local zone": {Time: "02:15", Timezone: "Local"},
	} {
		if _, err := NewBackupSchedule(options); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	s, err := NewBackupSchedule(BackupScheduleOptions{Time: "02:15", Timezone: "Asia/Kolkata", Weekdays: "Saturday, Monday"})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(s.selectedDays(), ","); got != "Monday,Saturday" {
		t.Fatalf("selected days %q", got)
	}

	opts, db, settings := stageArchiveBase(t)
	opts.SQLiteSourceDirectory, opts.StackStageDirectory = "", ""
	archive, err := configureStageArchive(settings, db, opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.configure(archive); err == nil {
		t.Fatal("schedule without SQLite capture accepted")
	}
	auto, err := NewBackupSchedule(BackupScheduleOptions{Time: "02:15", Timezone: "UTC", AutoQuarantine: true})
	if err != nil {
		t.Fatal(err)
	}
	opts, db, settings = stageArchiveBase(t)
	archive, err = configureStageArchive(settings, db, opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := auto.configure(archive); err == nil || !strings.Contains(err.Error(), "auto-quarantine") {
		t.Fatalf("auto-quarantine without a verifier: %v", err)
	}
	var none *BackupSchedule
	if none.configure(archive) != nil || none.isBackupStale(nil, time.Now()) {
		t.Fatal("nil schedule misbehaved")
	}
}

func TestBackupStaleness(t *testing.T) {
	s, err := NewBackupSchedule(BackupScheduleOptions{Time: "02:15", Timezone: "UTC", FreshnessHours: 26})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	recent, old := now.Add(-time.Hour), now.Add(-30*time.Hour)
	for name, c := range map[string]struct {
		entry *state.StageArchiveEntry
		stale bool
	}{
		"none":       {nil, true},
		"unsealed":   {&state.StageArchiveEntry{StageArchive: state.StageArchive{Status: "unconfirmed", FinishedAt: &recent}}, true},
		"unfinished": {&state.StageArchiveEntry{StageArchive: state.StageArchive{Status: "sealed"}}, true},
		"recent":     {&state.StageArchiveEntry{StageArchive: state.StageArchive{Status: "sealed", FinishedAt: &recent}}, false},
		"old":        {&state.StageArchiveEntry{StageArchive: state.StageArchive{Status: "sealed", FinishedAt: &old}}, true},
	} {
		if got := s.isBackupStale(c.entry, now); got != c.stale {
			t.Fatalf("%s: stale=%t", name, got)
		}
	}
}

func TestScheduleRunRecordsStaleBackupOnce(t *testing.T) {
	s, db := configuredSchedule(t, BackupScheduleOptions{Time: "02:15", Timezone: "UTC", FreshnessHours: 1})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		page, _, err := db.HistoryPage(t.Context(), 0, "", 20)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, item := range page {
			found = found || item.Action == "backup_stale"
		}
		if found {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("stale backup was not recorded")
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	<-done
}
