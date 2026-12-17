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

func (s *Store) SetSchedulePause(ctx context.Context, expected int64, paused bool, now time.Time) (SchedulePause, error) {
	if expected < 0 || now.UnixMilli() <= 0 {
		return SchedulePause{}, errors.New("invalid backup schedule control update")
	}
	var value SchedulePause
	err := s.db.QueryRowContext(ctx, `
	 UPDATE schedule_pause
	 SET revision = revision + CASE WHEN paused = ? THEN 0 ELSE 1 END,
	     changed_at_ms = CASE WHEN paused = ? THEN changed_at_ms ELSE max(changed_at_ms, ?) END,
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
	return value, nil
}

// ReserveScheduledArchive serializes the pause check with the reservation.
// A resume never backfills a slot at or before the transition. An existing
// reservation belongs to its in-progress operation and is never canceled.
func (s *Store) ReserveScheduledArchive(ctx context.Context, id string, now, slot time.Time, scope string) (bool, error) {
	return s.reserveScheduled(ctx, id, now, slot, scope, nil)
}

// ReserveScheduledAtRevision prevents a stale worker snapshot from running
// even when its old due minute is later than a just-saved schedule's cutoff.
func (s *Store) ReserveScheduledAtRevision(ctx context.Context, id string, now, slot time.Time, scope string, revision int64) (bool, error) {
	if revision < 0 {
		return false, errors.New("invalid backup schedule revision")
	}
	return s.reserveScheduled(ctx, id, now, slot, scope, revision)
}

func (s *Store) reserveScheduled(ctx context.Context, id string, now, slot time.Time, scope string, revision any) (bool, error) {
	if !IsScheduledArchiveID(id) || slot.IsZero() || now.Before(slot) ||
		(scope != "" && !archiveDigestPattern.MatchString(scope)) {
		return false, errors.New("invalid scheduled archive reservation")
	}
	result, err := s.db.ExecContext(ctx, `
	 INSERT INTO stage_archive (stage_id, status, started_at, retention_scope)
	 SELECT ?, 'reserved', ?, nullif(?, '')
	 FROM schedule_pause
	 WHERE singleton = 1 AND paused = 0 AND changed_at_ms < ? AND (? IS NULL OR revision = ?)
	 ON CONFLICT(stage_id) DO NOTHING
	`, id, now.UTC().Format(time.RFC3339Nano), scope, slot.UnixMilli(), revision, revision)
	if err != nil {
		return false, fmt.Errorf("reserve eligible scheduled archive: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("read scheduled archive reservation result: %w", err)
	}
	return rows == 1, nil
}
