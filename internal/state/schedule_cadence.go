package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

const scheduleCadenceSchema = `
 ALTER TABLE schedule_pause ADD COLUMN override_time TEXT NOT NULL DEFAULT '' CHECK(length(override_time) IN (0,5));
 ALTER TABLE schedule_pause ADD COLUMN override_zone TEXT NOT NULL DEFAULT '' CHECK(length(override_zone) <= 64);
 ALTER TABLE schedule_pause ADD COLUMN override_days TEXT NOT NULL DEFAULT '' CHECK(length(override_days) <= 80);
 PRAGMA user_version = 14;
`

type ScheduleCadence struct {
	Time     string
	Timezone string
	Weekdays string
}

type ScheduleControl struct {
	SchedulePause
	Cadence     *ScheduleCadence
	ChangedAtMS int64
	BootAtMS    int64
}

func (s *Store) ScheduleControl(ctx context.Context) (ScheduleControl, error) {
	var value ScheduleControl
	var cadence ScheduleCadence
	err := s.db.QueryRowContext(ctx, `
	 SELECT revision, paused, changed_at_ms, boot_at_ms, override_time, override_zone, override_days
	   FROM schedule_pause WHERE singleton = 1
	`).Scan(&value.Revision, &value.Paused, &value.ChangedAtMS, &value.BootAtMS, &cadence.Time, &cadence.Timezone, &cadence.Weekdays)
	if err != nil {
		return ScheduleControl{}, fmt.Errorf("read effective backup schedule: %w", err)
	}
	if cadence.Time != "" || cadence.Timezone != "" || cadence.Weekdays != "" {
		value.Cadence = &cadence
	}
	return value, nil
}

// SetScheduleCadence shares the pause revision and cutoff with reservations.
// Saving the identical persisted value does not change the cutoff or revision.
func (s *Store) SetScheduleCadence(ctx context.Context, expected int64, value ScheduleCadence, now time.Time) (saved SchedulePause, resultErr error) {
	if expected < 0 || now.UnixMilli() <= 0 || len(value.Time) != 5 || value.Timezone == "" || len(value.Timezone) > 64 || len(value.Weekdays) > 80 {
		return SchedulePause{}, errors.New("invalid backup cadence update")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return SchedulePause{}, fmt.Errorf("begin backup cadence update: %w", err)
	}
	defer finishTx(tx, &resultErr)
	var prior ScheduleCadence
	if err := tx.QueryRowContext(ctx, `
	 SELECT override_time, override_zone, override_days FROM schedule_pause WHERE singleton = 1 AND revision = ?
	`, expected).Scan(&prior.Time, &prior.Timezone, &prior.Weekdays); errors.Is(err, sql.ErrNoRows) {
		return SchedulePause{}, ErrSchedulePauseChanged
	} else if err != nil {
		return SchedulePause{}, fmt.Errorf("read current backup cadence: %w", err)
	}
	err = tx.QueryRowContext(ctx, `
	 UPDATE schedule_pause
	    SET revision = revision + CASE WHEN override_time = ? AND override_zone = ? AND override_days = ? THEN 0 ELSE 1 END,
	        changed_at_ms = CASE WHEN override_time = ? AND override_zone = ? AND override_days = ? THEN changed_at_ms ELSE ? END,
	        override_time = ?, override_zone = ?, override_days = ?
	  WHERE singleton = 1 AND revision = ?
	  RETURNING revision, paused
	`, value.Time, value.Timezone, value.Weekdays,
		value.Time, value.Timezone, value.Weekdays, now.UnixMilli(),
		value.Time, value.Timezone, value.Weekdays, expected).Scan(&saved.Revision, &saved.Paused)
	if errors.Is(err, sql.ErrNoRows) {
		return SchedulePause{}, ErrSchedulePauseChanged
	}
	if err != nil {
		return SchedulePause{}, fmt.Errorf("save backup cadence: %w", err)
	}
	if prior != value {
		if err := s.writeAuditSubjectAt(ctx, tx, "schedule_cadence_changed", "", now); err != nil {
			return SchedulePause{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return SchedulePause{}, fmt.Errorf("commit backup cadence: %w", err)
	}
	return saved, nil
}
