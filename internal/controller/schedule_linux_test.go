//go:build linux

package controller

import (
	"bytes"
	"context"
	"database/sql"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func TestScheduledArchiveSealsAndDoesNotReplayAfterRestart(t *testing.T) {
	root := t.TempDir()
	work := filepath.Join(root, "work")
	vault := filepath.Join(root, "vault")
	replica := filepath.Join(root, "secondary")
	marker := strings.Repeat("c", 64)
	source := filepath.Join(root, "source")
	for _, path := range []string{work, vault, replica, filepath.Join(source, "config", "db")} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(replica, replicaMarker), []byte(marker+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	writer, err := sql.Open("sqlite", filepath.Join(source, "config", "db", "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := writer.Close(); err != nil {
			t.Error(err)
		}
	}()
	if _, err := writer.ExecContext(t.Context(), "CREATE TABLE observed(value TEXT); INSERT INTO observed VALUES ('committed')"); err != nil {
		t.Fatal(err)
	}
	key, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	opts := StageArchiveOptions{ID: "manual", StageDirectory: work, VaultDirectory: vault,
		SQLiteSourceDirectory: source, Recipient: key.Recipient().String(), RetentionScopeID: "scheduled-test"}
	path := filepath.Join(root, "private", "controller.sqlite")
	db, err := state.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if db == nil {
			return
		}
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	makeSchedule := func(db *state.Store) *BackupSchedule {
		t.Helper()
		schedule, err := NewBackupSchedule(BackupScheduleOptions{LegacyDailyUTC: "02:15", ReplicaDirectory: replica, ReplicaMarker: marker})
		if err != nil {
			t.Fatal(err)
		}
		settings := &settingsEndpoints{origin: inventoryOrigin, db: db}
		archive, err := configureStageArchive(settings, db, opts)
		if err != nil {
			t.Fatal(err)
		}
		if err := schedule.configure(archive); err != nil {
			t.Fatal(err)
		}
		return schedule
	}
	now := time.Date(2026, 12, 17, 2, 15, 0, 0, time.UTC)
	schedule := makeSchedule(db)
	if got := schedule.slotOn(schedule.calendarDay(now.In(time.FixedZone("UTC+05:30", 19800)))); !got.Equal(now) {
		t.Fatalf("expected UTC slot, got %s", got)
	}
	const id = "scheduled-pangolin-20261217"
	if schedule.dueID(now.Add(-time.Second)) != "" ||
		schedule.dueID(now.Add(9*time.Minute)) != id ||
		schedule.dueID(now.Add(10*time.Minute)) != "" {
		t.Fatal("missed or future slots must not be replayed")
	}
	schedule.archive.slot <- struct{}{}
	if done, err := schedule.capture(t.Context(), id, now); err != nil || done {
		t.Fatalf("attempt should defer during manual capture: done=%t err=%v", done, err)
	}
	<-schedule.archive.slot
	if done, err := schedule.capture(t.Context(), id, now); err != nil || !done {
		t.Fatalf("attempt result: done=%t err=%v", done, err)
	}
	entry, err := db.LatestScheduledArchive(t.Context())
	if err != nil || entry == nil || entry.ID != id || entry.Status != "sealed" || len(entry.CiphertextSHA256) != 64 {
		t.Fatalf("sealed scheduled state missing: entry=%+v err=%v", entry, err)
	}
	filename := filepath.Join(vault, id+".age")
	f, err := os.Open(filename)
	if err != nil {
		t.Fatal(err)
	}
	_, verifyErr := backup.VerifyEncrypted(f, backup.DefaultLimits(), key.String())
	closeErr := f.Close()
	if verifyErr != nil || closeErr != nil {
		t.Fatalf("scheduled file did not verify: %v / %v", verifyErr, closeErr)
	}

	secondaryFile := filepath.Join(replica, id+".age")
	original, err := os.ReadFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	copied, err := os.ReadFile(secondaryFile)
	if err != nil || !bytes.Equal(original, copied) {
		t.Fatalf("secondary copy not identical: %v", err)
	}
	recorded, err := db.ScheduledArchiveReplica(t.Context(), id, schedule.archive.scope, schedule.replica.enrollment)
	if err != nil || recorded.Status != "verified" || recorded.CheckedAt == "" {
		t.Fatalf("secondary result missing: %+v / %v", recorded, err)
	}
	if err := os.Rename(filename, filename+".kept"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = nil
	reopened, err := state.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := reopened.Close(); err != nil {
			t.Error(err)
		}
	}()
	schedule = makeSchedule(reopened)
	if done, err := schedule.capture(t.Context(), id, now.Add(time.Minute)); err != nil || !done {
		t.Fatalf("existing slot deduplication failed: done=%t err=%v", done, err)
	}
	if _, err := os.Stat(filename); !os.IsNotExist(err) {
		t.Fatalf("replayed scheduled backup: %v", err)
	}
	stored, err := reopened.ScheduledArchiveReplica(t.Context(), id, schedule.archive.scope, schedule.replica.enrollment)
	if err != nil || stored != recorded {
		t.Fatalf("secondary result did not survive restart: %+v / %v", stored, err)
	}
	stale, err := reopened.ScheduledArchiveReplica(t.Context(), id, schedule.archive.scope, strings.Repeat("e", 64))
	if err != nil || stale.Status != "unconfirmed" {
		t.Fatalf("old enrollment appeared current: %+v / %v", stale, err)
	}
	const interrupted = "scheduled-pangolin-20261218"
	if err := reopened.ReserveStageArchive(t.Context(), interrupted, now.AddDate(0, 0, 1)); err != nil {
		t.Fatal(err)
	}
	if done, err := schedule.capture(t.Context(), interrupted, now.AddDate(0, 0, 1)); err != nil || !done {
		t.Fatalf("interrupted slot must be left reserved: done=%t err=%v", done, err)
	}
	entry, err = reopened.LatestScheduledArchive(t.Context())
	if err != nil || entry == nil || entry.ID != interrupted || entry.Status != "reserved" {
		t.Fatalf("interrupted scheduled state lost: entry=%+v err=%v", entry, err)
	}
	if _, err := os.Stat(filepath.Join(vault, interrupted+".age")); !os.IsNotExist(err) {
		t.Fatalf("replayed interrupted archive: %v", err)
	}

	// After changing zones the next recorded local date can sort before an
	// existing local date; status still reflects the last reservation.
	const olderLocalDate = "scheduled-pangolin-20261216"
	if err := reopened.ReserveStageArchive(t.Context(), olderLocalDate, now.AddDate(0, 0, 2)); err != nil {
		t.Fatal(err)
	}
	entry, err = reopened.LatestScheduledArchive(t.Context())
	if err != nil || entry == nil || entry.ID != olderLocalDate {
		t.Fatalf("expected latest recorded attempt, not highest local date: entry=%+v err=%v", entry, err)
	}

	const conflictID = "scheduled-pangolin-20261220"
	conflict := filepath.Join(replica, conflictID+".age")
	if err := os.WriteFile(conflict, []byte("occupied"), 0600); err != nil {
		t.Fatal(err)
	}
	if done, err := schedule.capture(t.Context(), conflictID, now.AddDate(0, 0, 3)); err != nil || !done {
		t.Fatalf("secondary failure changed primary result: done=%t / %v", done, err)
	}
	failed, err := reopened.ScheduledArchiveReplica(t.Context(), conflictID, schedule.archive.scope, schedule.replica.enrollment)
	if err != nil || failed.Status != "unconfirmed" || failed.CheckedAt == "" {
		t.Fatalf("secondary failure was not recorded: %+v / %v", failed, err)
	}
	if content, err := os.ReadFile(conflict); err != nil || string(content) != "occupied" {
		t.Fatalf("occupied copy changed: %v", err)
	}
	if sealed, err := reopened.StageArchive(t.Context(), conflictID); err != nil || sealed == nil || sealed.Status != "sealed" {
		t.Fatalf("primary not sealed after secondary collision: %+v / %v", sealed, err)
	}
	run, stop := context.WithCancel(t.Context())
	stop()
	schedule.Run(run)
}

func TestBackupScheduleOffAndProtected(t *testing.T) {
	for _, bad := range []string{"2:15", "24:00", "2:15 PM", "02:15Z"} {
		if schedule, err := NewBackupSchedule(BackupScheduleOptions{LegacyDailyUTC: bad}); err == nil || schedule != nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	const path = "/backup-schedule"
	h, _ := inventoryFixture(t, InventoryOptions{})
	if response := inventoryRequest(t, h, http.MethodGet, path, nil, "", false); response.Code != http.StatusUnauthorized {
		t.Fatalf("schedule status without operator auth: %d", response.Code)
	}
	result := assertDecoded[map[string]bool](t, inventoryRequest(t, h, http.MethodGet, path, nil, "", true), http.StatusOK)
	if enabled, ok := result["enabled"]; !ok || enabled {
		t.Fatalf("default backup scheduling not off: %v", result)
	}
}

func TestSchedulePauseAPIRequiresEnrollmentOriginAndCurrentRevision(t *testing.T) {
	root := t.TempDir()
	key, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	opts := StageArchiveOptions{
		ID: "manual", StageDirectory: filepath.Join(root, "work"), VaultDirectory: filepath.Join(root, "vault"),
		SQLiteSourceDirectory: filepath.Join(root, "source"), Recipient: key.Recipient().String(),
	}
	for _, path := range []string{opts.StageDirectory, opts.VaultDirectory, filepath.Join(opts.SQLiteSourceDirectory, "config", "db")} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	const path = "/backup-schedule/pause"
	payload := map[string]any{"revision": 0, "paused": true}
	for _, allowed := range []bool{false, true} {
		schedule, err := NewBackupSchedule(BackupScheduleOptions{LegacyDailyUTC: "02:15", AllowPause: allowed})
		if err != nil {
			t.Fatal(err)
		}
		h, _ := inventoryFixture(t, InventoryOptions{StageArchive: opts, BackupSchedule: schedule})
		if code := inventoryRequest(t, h, http.MethodPut, path, payload, inventoryOrigin, false).Code; code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated change returned %d", code)
		}
		if code := inventoryRequest(t, h, http.MethodPut, path, payload, "https://other.example.test", true).Code; code != http.StatusForbidden {
			t.Fatalf("cross-origin change returned %d", code)
		}
		if !allowed {
			if code := inventoryRequest(t, h, http.MethodPut, path, payload, inventoryOrigin, true).Code; code != http.StatusConflict {
				t.Fatalf("unapproved pause returned %d", code)
			}
			continue
		}
		for _, body := range []string{`{"revision":0}`, `{"paused":true}`, `{"revision":0,"paused":null}`, `{"revision":0,"paused":true,"time":"1"}`, `{"revision":0,"paused":true,"paused":false}`} {
			if code := inventoryRequest(t, h, http.MethodPut, path, body, inventoryOrigin, true).Code; code != http.StatusBadRequest {
				t.Fatalf("malformed command returned %d", code)
			}
		}
		pause := assertDecoded[state.SchedulePause](t, inventoryRequest(t, h, http.MethodPut, path, payload, inventoryOrigin, true), http.StatusOK)
		if !pause.Paused || pause.Revision != 1 {
			t.Fatalf("unexpected pause state: %+v", pause)
		}
		snapshot := assertDecoded[struct {
			CanPause bool                `json:"canPause"`
			Pause    state.SchedulePause `json:"pause"`
			NextUTC  *time.Time          `json:"nextUtc"`
		}](t, inventoryRequest(t, h, http.MethodGet, "/backup-schedule", nil, "", true), http.StatusOK)
		if !snapshot.CanPause || snapshot.Pause != pause || snapshot.NextUTC != nil {
			t.Fatalf("paused schedule advertised a next slot: %+v", snapshot)
		}
		if code := inventoryRequest(t, h, http.MethodPut, path, map[string]any{"revision": 0, "paused": false}, inventoryOrigin, true).Code; code != http.StatusPreconditionFailed {
			t.Fatalf("stale controller change returned %d", code)
		}
	}
}

func TestUnrecordedScheduledSlotUsesPersistedCutoff(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private", "controller.sqlite")
	db, err := state.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	cadence := state.ScheduleCadence{Time: "08:00", Timezone: "Asia/Kolkata", Weekdays: "Friday"}
	slot := time.Date(2026, 12, 18, 2, 30, 0, 0, time.UTC)
	if _, err := db.SetScheduleCadence(t.Context(), 0, cadence, slot.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = state.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	s, err := NewBackupSchedule(BackupScheduleOptions{Time: cadence.Time, Timezone: cadence.Timezone, Weekdays: cadence.Weekdays})
	if err != nil {
		t.Fatal(err)
	}
	s.db = db
	control, err := db.ScheduleControl(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	check := func(now time.Time, c state.ScheduleControl, want bool) {
		t.Helper()
		got, err := s.unrecordedSlot(t.Context(), now, c)
		if err != nil || (got != nil) != want || (got != nil && !got.Equal(slot)) {
			t.Fatalf("now=%s: unrecorded=%v want=%t err=%v", now, got, want, err)
		}
	}
	check(slot.Add(9*time.Minute), control, false)
	check(slot.Add(10*time.Minute), control, true)
	unknown := control
	unknown.Cadence = nil
	check(slot.Add(time.Hour), unknown, false)
	edited := control
	edited.ChangedAtMS = slot.UnixMilli()
	check(slot.Add(time.Hour), edited, false)
	if _, err := db.SetSchedulePause(t.Context(), control.Revision, true, slot.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	check(slot.Add(time.Hour), control, false) // stale read raced with a pause
	paused, err := db.ScheduleControl(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	check(slot.Add(time.Hour), paused, false)
	if _, err := db.SetSchedulePause(t.Context(), paused.Revision, false, slot.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	resumed, err := db.ScheduleControl(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	check(slot.Add(2*time.Hour), resumed, false)
	// A later scheduled attempt has its own status, not an absence.
	next := slot.AddDate(0, 0, 7)
	if ok, err := db.ReserveScheduledAtRevision(t.Context(), "scheduled-pangolin-20261225", next, next, "", resumed.Revision); err != nil || !ok {
		t.Fatalf("could not reserve next slot: %t %v", ok, err)
	}
	check(next.Add(time.Hour), resumed, false)
}
