package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

const schedulePauseSchema = `
 CREATE TABLE schedule_pause (
  singleton INTEGER PRIMARY KEY CHECK(singleton = 1),
  revision INTEGER NOT NULL CHECK(revision >= 0),
  paused INTEGER NOT NULL CHECK(paused IN (0, 1)),
  changed_at_ms INTEGER NOT NULL CHECK(changed_at_ms >= 0)
 ) STRICT;
 INSERT INTO schedule_pause VALUES (1, 0, 0, 0);
`

var ErrSchedulePauseChanged = errors.New("backup schedule control changed")

type SchedulePause struct {
	Revision int64 `json:"revision"`
	Paused   bool  `json:"paused"`
}

func (s *Store) SchedulePause(ctx context.Context) (SchedulePause, error) {
	var value SchedulePause
	err := s.db.QueryRowContext(ctx, "SELECT revision, paused FROM schedule_pause WHERE singleton = 1").Scan(&value.Revision, &value.Paused)
	if err != nil {
		return SchedulePause{}, fmt.Errorf("read backup schedule control: %w", err)
	}
	return value, nil
}

func (s *Store) SetSchedulePause(ctx context.Context, expected int64, paused bool, now time.Time) (value SchedulePause, resultErr error) {
	if expected < 0 || now.UnixMilli() <= 0 {
		return SchedulePause{}, errors.New("invalid backup schedule control update")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return SchedulePause{}, fmt.Errorf("begin backup schedule control update: %w", err)
	}
	defer finishTx(tx, &resultErr)
	var priorPaused bool
	if err := tx.QueryRowContext(ctx, "SELECT paused FROM schedule_pause WHERE singleton = 1 AND revision = ?", expected).Scan(&priorPaused); errors.Is(err, sql.ErrNoRows) {
		return SchedulePause{}, ErrSchedulePauseChanged
	} else if err != nil {
		return SchedulePause{}, fmt.Errorf("read current backup schedule control: %w", err)
	}
	err = tx.QueryRowContext(ctx, `
	 UPDATE schedule_pause
	 SET revision = revision + CASE WHEN paused = ? THEN 0 ELSE 1 END,
	     changed_at_ms = CASE WHEN paused = ? THEN changed_at_ms ELSE ? END,
	     paused = ?
	 WHERE singleton = 1 AND revision = ?
	 RETURNING revision, paused
	`, paused, paused, now.UnixMilli(), paused, expected).Scan(&value.Revision, &value.Paused)
	if errors.Is(err, sql.ErrNoRows) {
		return SchedulePause{}, ErrSchedulePauseChanged
	}
	if err != nil {
		return SchedulePause{}, fmt.Errorf("save backup schedule control: %w", err)
	}
	if priorPaused != paused {
		action := "schedule_resumed"
		if paused {
			action = "schedule_paused"
		}
		if err := s.writeAuditSubjectAt(ctx, tx, action, "", now); err != nil {
			return SchedulePause{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return SchedulePause{}, fmt.Errorf("commit backup schedule control: %w", err)
	}
	return value, nil
}

// ScheduleSkipReason identifies why a due scheduled slot was not reserved (M-1).
type ScheduleSkipReason string

const (
	ScheduleReserved        ScheduleSkipReason = ""
	ScheduleSkipPaused      ScheduleSkipReason = "paused"
	ScheduleSkipCutoff      ScheduleSkipReason = "before_cutoff"
	ScheduleSkipRevision    ScheduleSkipReason = "revision_changed"
	ScheduleSkipAlreadyUsed ScheduleSkipReason = "already_recorded"
)

// EnsureScheduleBootCutoff records the controller's first boot timestamp when
// unset so env-only schedules can detect missed slots without false startup alarms (M-8).
func (s *Store) EnsureScheduleBootCutoff(ctx context.Context, now time.Time) error {
	if now.UnixMilli() <= 0 {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `
	 UPDATE schedule_pause SET boot_at_ms = ? WHERE singleton = 1 AND boot_at_ms = 0
	`, now.UnixMilli())
	return err
}

// ClampScheduleCutoff repairs future-skewed schedule timestamps (> now + tolerance)
// so a corrected system clock cannot wedge scheduled backups forever (M-1).
func (s *Store) ClampScheduleCutoff(ctx context.Context, now time.Time, tolerance time.Duration) (bool, error) {
	if now.UnixMilli() <= 0 {
		return false, nil
	}
	maxAllowed := now.Add(tolerance).UnixMilli()
	nowMS := now.UnixMilli()
	res, err := s.db.ExecContext(ctx, `
	 UPDATE schedule_pause
	 SET changed_at_ms = CASE WHEN changed_at_ms > ? THEN ? ELSE changed_at_ms END,
	     boot_at_ms = CASE WHEN boot_at_ms > ? THEN ? ELSE boot_at_ms END
	 WHERE singleton = 1 AND (changed_at_ms > ? OR boot_at_ms > ?)
	`, maxAllowed, nowMS, maxAllowed, nowMS, maxAllowed, maxAllowed)
	if err != nil {
		return false, fmt.Errorf("clamp future schedule cutoff: %w", err)
	}
	n, err := res.RowsAffected()
	return err == nil && n > 0, err
}

// ReserveScheduledArchive serializes the pause check with the reservation.
// A resume never backfills a slot at or before the transition. An existing
// reservation belongs to its in-progress operation and is never canceled.
func (s *Store) ReserveScheduledArchive(ctx context.Context, id string, now, slot time.Time, scope string) (bool, error) {
	ok, _, err := s.reserveScheduled(ctx, id, now, slot, scope, nil)
	return ok, err
}

// ReserveScheduledAtRevision prevents a stale worker snapshot from running
// even when its old due minute is later than a just-saved schedule's cutoff.
func (s *Store) ReserveScheduledAtRevision(ctx context.Context, id string, now, slot time.Time, scope string, revision int64) (bool, error) {
	if revision < 0 {
		return false, errors.New("invalid backup schedule revision")
	}
	ok, _, err := s.reserveScheduled(ctx, id, now, slot, scope, revision)
	return ok, err
}

// ReserveScheduledDetailed returns both reservation status and a typed skip reason (M-1).
func (s *Store) ReserveScheduledDetailed(ctx context.Context, id string, now, slot time.Time, scope string, revision int64) (bool, ScheduleSkipReason, error) {
	if revision < 0 {
		return false, "", errors.New("invalid backup schedule revision")
	}
	return s.reserveScheduled(ctx, id, now, slot, scope, revision)
}

func (s *Store) reserveScheduled(ctx context.Context, id string, now, slot time.Time, scope string, revision any) (bool, ScheduleSkipReason, error) {
	if !IsScheduledArchiveID(id) || slot.IsZero() || now.Before(slot) ||
		(scope != "" && !archiveDigestPattern.MatchString(scope)) {
		return false, "", errors.New("invalid scheduled archive reservation")
	}
	result, err := s.db.ExecContext(ctx, `
	 INSERT INTO stage_archive (stage_id, status, started_at, retention_scope, seq)
	 SELECT ?, 'reserved', ?, nullif(?, ''), coalesce((SELECT max(seq) FROM stage_archive), 0) + 1
	 FROM schedule_pause
	 WHERE singleton = 1 AND paused = 0 AND changed_at_ms < ? AND (? IS NULL OR revision = ?)
	 ON CONFLICT(stage_id) DO NOTHING
	`, id, now.UTC().Format(time.RFC3339Nano), scope, slot.UnixMilli(), revision, revision)
	if err != nil {
		return false, "", fmt.Errorf("reserve eligible scheduled archive: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return false, "", fmt.Errorf("read scheduled archive reservation result: %w", err)
	}
	if rows == 1 {
		return true, ScheduleReserved, nil
	}
	var curRev, changedAtMS int64
	var paused bool
	var exists bool
	if err := s.db.QueryRowContext(ctx, `
	 SELECT p.revision, p.paused, p.changed_at_ms,
	  EXISTS(SELECT 1 FROM stage_archive a WHERE a.stage_id = ?)
	 FROM schedule_pause p WHERE p.singleton = 1
	`, id).Scan(&curRev, &paused, &changedAtMS, &exists); err != nil {
		return false, "", fmt.Errorf("inspect skipped scheduled archive: %w", err)
	}
	switch {
	case exists:
		return false, ScheduleSkipAlreadyUsed, nil
	case revision != nil && curRev != revision.(int64):
		return false, ScheduleSkipRevision, nil
	case paused:
		return false, ScheduleSkipPaused, nil
	case changedAtMS >= slot.UnixMilli():
		return false, ScheduleSkipCutoff, nil
	default:
		return false, ScheduleSkipAlreadyUsed, nil
	}
}
