//go:build linux

package controller

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

type healthView struct {
	OK               bool       `json:"ok"`
	ScheduleEnabled  bool       `json:"scheduleEnabled"`
	SchedulePaused   bool       `json:"schedulePaused"`
	ScheduleTimezone string     `json:"scheduleTimezone"`
	NextScheduledUTC *time.Time `json:"nextScheduledUtc"`
	BackupStale      bool       `json:"backupStale"`
	FreshnessHours   int        `json:"freshnessHours"`
	VaultReachable   bool       `json:"vaultReachable"`
	NewestSealed     *struct {
		ID string `json:"id"`
	} `json:"newestSealed"`
	NewestVerified *struct {
		ID string `json:"id"`
	} `json:"newestVerified"`
}

func readHealth(t *testing.T, f migrationFlow) healthView {
	t.Helper()
	rec := inventoryRequest(t, f.h, "GET", "/health", nil, "", true)
	assertStatus(t, rec, 200)
	var view healthView
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	return view
}

// Health shows the newest sealed and verified copies only while their vault
// files are still there, and reports the schedule's next slot.
func TestHealthShowsVerifiedCopyAndSchedule(t *testing.T) {
	f := newMigrationFlow(t)
	schedule, err := NewBackupSchedule(BackupScheduleOptions{Time: "02:15", Timezone: "Asia/Kolkata", FreshnessHours: 30, AllowPause: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := schedule.configure(f.e.archive); err != nil {
		t.Fatal(err)
	}
	f.e.schedule = schedule

	view := readHealth(t, f)
	if !view.OK || !view.ScheduleEnabled || view.ScheduleTimezone != "Asia/Kolkata" || view.NextScheduledUTC == nil || view.FreshnessHours != 30 {
		t.Fatalf("schedule not reported: %+v", view)
	}
	if !view.VaultReachable || view.NewestSealed == nil || view.NewestVerified == nil ||
		view.NewestSealed.ID != f.e.archive.config.ID || view.NewestVerified.ID != f.e.archive.config.ID {
		t.Fatalf("vault copies not reported: %+v", view)
	}

	if _, err := f.e.db.(*state.Store).SetSchedulePause(t.Context(), 0, true, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(f.e.archive.config.VaultDirectory, f.e.archive.config.ID+".age")); err != nil {
		t.Fatal(err)
	}
	view = readHealth(t, f)
	if !view.SchedulePaused || view.NextScheduledUTC != nil {
		t.Fatalf("paused schedule still shows a next slot: %+v", view)
	}
	if view.NewestSealed != nil || view.NewestVerified != nil {
		t.Fatalf("health still points at a copy whose vault file is gone: %+v", view)
	}
}
