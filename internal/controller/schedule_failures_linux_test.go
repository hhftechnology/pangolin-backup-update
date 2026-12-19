//go:build linux

package controller

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

type scheduleFault struct {
	*state.Store
	fault string
}

func (s scheduleFault) ScheduleControl(context.Context) (state.ScheduleControl, error) {
	switch s.fault {
	case "control":
		return state.ScheduleControl{}, io.ErrUnexpectedEOF
	case "cadence":
		return state.ScheduleControl{Cadence: &state.ScheduleCadence{Time: "invalid"}}, nil
	}
	return state.ScheduleControl{BootAtMS: 1}, nil
}

func (s scheduleFault) StageArchive(context.Context, string) (*state.StageArchive, error) {
	return nil, io.ErrUnexpectedEOF
}

func (s scheduleFault) SetScheduleCadence(context.Context, int64, state.ScheduleCadence, time.Time) (state.SchedulePause, error) {
	return state.SchedulePause{}, io.ErrUnexpectedEOF
}

func (s scheduleFault) ScheduledArchiveReplica(context.Context, string, string, string) (state.ScheduledArchiveReplica, error) {
	return state.ScheduledArchiveReplica{}, io.ErrUnexpectedEOF
}

func TestScheduleStatusDoesNotHideUnavailableState(t *testing.T) {
	s, db := configuredSchedule(t, BackupScheduleOptions{Time: "02:15", Timezone: "UTC", AllowEdit: true})
	for _, fault := range []string{"control", "cadence", "slot"} {
		s.db = scheduleFault{db, fault}
		assertStatus(t, scheduleStatus(t, s), 503)
	}
	h, e := inventoryFixture(t, InventoryOptions{})
	e.schedule = s
	assertStatus(t, inventoryRequest(t, h, "PUT", "/backup-schedule/cadence", map[string]any{"revision": 0, "atLocal": "04:15", "timezone": "UTC"}, inventoryOrigin, true), 503)
	ctx := t.Context()
	now := time.Now().UTC()
	id := "scheduled-pangolin-" + now.Format("20060102")
	if ok, err := db.ReserveScheduledArchive(ctx, id, now, now, s.archive.scope); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := db.FinishStageArchive(ctx, id, strings.Repeat("a", 64), now); err != nil {
		t.Fatal(err)
	}
	s.db = db
	s.replica = &scheduledReplica{db: scheduleFault{db, "replica"}, dir: privateDir(t)}
	if view := e.settings.effective(state.Settings{}); view.SecondaryVault != s.replica.dir {
		t.Fatal("configured vault missing from overview")
	}
	w := scheduleStatus(t, s)
	assertStatus(t, w, 503)
	if !strings.Contains(w.Body.String(), "secondary vault") {
		t.Fatal(w.Body)
	}
}

func TestInterruptedCaptureDoesNotReplayClosedSlot(t *testing.T) {
	s, db := configuredSchedule(t, BackupScheduleOptions{Time: "02:15", Timezone: "UTC", CatchUp: true})
	ctx := t.Context()
	control, err := db.ScheduleControl(ctx)
	if err != nil {
		t.Fatal(err)
	}
	tomorrow := time.Now().UTC().AddDate(0, 0, 1)
	now := time.Date(tomorrow.Year(), tomorrow.Month(), tomorrow.Day(), 8, 0, 0, 0, time.UTC)
	control.BootAtMS = now.Add(-24 * time.Hour).UnixMilli()
	id := "scheduled-pangolin-" + now.Format("20060102")
	if got := s.nextAttemptID(ctx, now, control); got != id {
		t.Fatalf("missed slot %q", got)
	}
	s.db = scheduleFault{db, "control"}
	if ok, err := s.capture(ctx, id, now); ok || err == nil {
		t.Fatal("capture proceeded without schedule control")
	}
	s.db = struct{ scheduledArchiveStore }{db}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if ok, err := s.captureAt(cancelled, id, now, control.Revision); ok || err == nil {
		t.Fatal("ignored reservation failure")
	}
	s.archive.config.StageDirectory = filepath.Join(t.TempDir(), "unavailable")
	if ok, err := s.captureAt(ctx, id, now, control.Revision); !ok || err == nil {
		t.Fatalf("lost capture failure: %t %v", ok, err)
	}
	if row, err := db.StageArchive(ctx, id); err != nil || row == nil || row.Status != "unconfirmed" || row.CiphertextSHA256 != "" {
		t.Fatalf("bad failed attempt %+v %v", row, err)
	}
	if ok, err := s.captureAt(ctx, id, now, control.Revision); !ok || err != nil {
		t.Fatal("duplicate slot should not capture twice")
	}
	s.db = db
	if got := s.nextAttemptID(ctx, now, control); got != "" {
		t.Fatal("replayed closed slot", got)
	}
}

// Use virtual time so the test exercises the real polling loops without
// sleeping for minutes, opening sockets, or racing a wall-clock boundary.
type pollingSchedule struct {
	scheduledArchiveStore
	scheduledArchiveExtendedStore
	reservations int
}

func (s *pollingSchedule) ScheduleControl(context.Context) (state.ScheduleControl, error) {
	return state.ScheduleControl{}, nil
}

func (s *pollingSchedule) ClampScheduleCutoff(context.Context, time.Time, time.Duration) (bool, error) {
	return s.reservations == 0, nil
}

func (s *pollingSchedule) ReserveScheduledDetailed(context.Context, string, time.Time, time.Time, string, int64) (bool, state.ScheduleSkipReason, error) {
	s.reservations++
	if s.reservations == 1 {
		return false, "", io.ErrUnexpectedEOF
	}
	return false, state.ScheduleSkipAlreadyUsed, nil
}

func TestSchedulePollingRetriesReservationButNotClosedSlot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := &pollingSchedule{}
		s := &BackupSchedule{at: time.Now().UTC(), location: time.UTC, db: db, archive: &stagedArchiveEndpoints{slot: make(chan struct{}, 1)}}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go s.Run(ctx)
		time.Sleep(91 * time.Second)
		cancel()
		synctest.Wait()
		if db.reservations != 2 || len(s.archive.slot) != 0 {
			t.Fatalf("expected retry then suppression; reservations=%d", db.reservations)
		}
	})
}

type releaseStoreFailure struct {
	AutomaticUpdateStore
	attempts []time.Time
}

func (s *releaseStoreFailure) ReserveAutomaticUpdate(_ context.Context, _ string, now time.Time) (bool, error) {
	s.attempts = append(s.attempts, now)
	return false, io.ErrUnexpectedEOF
}

func TestAutomaticLookupWaitsAndRetriesWithoutLeakingItsSlot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := &releaseStoreFailure{}
		worker, err := NewAutomaticUpdate("1.2.3", db)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		worker.shared = &updateCheck{slot: make(chan struct{}, 1)}
		worker.shared.slot <- struct{}{}
		if err := worker.runAttempt(ctx, time.Now()); err != nil || len(db.attempts) != 0 {
			t.Fatal("busy worker reserved")
		}
		<-worker.shared.slot
		start := time.Now()
		go worker.Run(ctx)
		time.Sleep(66 * time.Second)
		cancel()
		synctest.Wait()
		if len(db.attempts) != 2 || db.attempts[0].Sub(start) != 5*time.Second || db.attempts[1].Sub(db.attempts[0]) != time.Minute {
			t.Fatalf("expected initial delay and one retry, got %v", db.attempts)
		}
		if len(worker.shared.slot) != 0 {
			t.Fatal("release check slot leaked")
		}
	})
}
