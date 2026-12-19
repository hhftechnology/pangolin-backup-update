//go:build linux

package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func scheduleStatus(t *testing.T, s *BackupSchedule) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	s.status(rec, httptest.NewRequest(http.MethodGet, "/api/v1/backup-schedule", nil))
	return rec
}

// The schedule status names a single legacy weekday, shows whether the
// newest scheduled archive reached the secondary vault, and reports when its
// saved state cannot be read.
func TestScheduleStatusWithSecondaryVault(t *testing.T) {
	s, db := configuredSchedule(t, BackupScheduleOptions{Time: "02:15", Timezone: "UTC", Weekday: "Saturday",
		ReplicaDirectory: privateDir(t), ReplicaMarker: strings.Repeat("b", 64), FreshnessHours: 30})
	ctx := t.Context()
	now := time.Now().UTC()
	const id = "scheduled-pangolin-20261219"
	digest := strings.Repeat("d", 64)
	if _, err := db.ReserveScheduledArchive(ctx, id, now, now, s.archive.scope); err != nil {
		t.Fatal(err)
	}
	if err := db.FinishStageArchive(ctx, id, digest, now); err != nil {
		t.Fatal(err)
	}
	if err := db.RecordScheduledArchiveReplica(ctx, id, s.archive.scope, digest, s.replica.enrollment, true, now); err != nil {
		t.Fatal(err)
	}
	rec := scheduleStatus(t, s)
	assertStatus(t, rec, http.StatusOK)
	var view struct {
		Weekday        string          `json:"weekday"`
		AtUTC          string          `json:"atUtc"`
		SecondaryVault bool            `json:"secondaryVault"`
		LatestReplica  json.RawMessage `json:"latestReplica"`
		Stale          bool            `json:"stale"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.Weekday != "Saturday" || view.AtUTC != "02:15" || !view.SecondaryVault || len(view.LatestReplica) == 0 || view.Stale {
		t.Fatalf("unexpected status: %s", rec.Body)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if rec := scheduleStatus(t, s); rec.Code != http.StatusServiceUnavailable || strings.Contains(rec.Body.String(), "sql") {
		t.Fatalf("closed store answered %d: %s", rec.Code, rec.Body)
	}
}
