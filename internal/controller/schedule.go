package controller

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

const scheduleGrace = 10 * time.Minute

type scheduledArchiveStore interface {
	stageArchiveStore
	LatestScheduledArchive(context.Context) (*state.StageArchiveEntry, error)
}

type BackupSchedule struct {
	at      time.Time
	archive *stagedArchiveEndpoints
	db      scheduledArchiveStore
}

func NewBackupSchedule(raw string) (*BackupSchedule, error) {
	if raw == "" {
		return nil, nil
	}
	at, err := time.Parse("15:04", raw)
	if err != nil || at.Format("15:04") != raw {
		return nil, errors.New("PABU_BACKUP_DAILY_UTC must be a 24-hour time (HH:MM UTC)")
	}
	return &BackupSchedule{at: at}, nil
}

func (s *BackupSchedule) configure(archive *stagedArchiveEndpoints) error {
	if s == nil {
		return nil
	}
	db, ok := archive.db.(scheduledArchiveStore)
	if !ok || archive.config.SQLiteSourceDirectory == "" {
		return errors.New("daily backup schedule requires enrolled Pangolin SQLite or recovery bundle capture and durable archive state")
	}
	s.archive, s.db = archive, db
	return nil
}

func (s *BackupSchedule) slot(now time.Time) time.Time {
	utc := now.UTC()
	return time.Date(utc.Year(), utc.Month(), utc.Day(), s.at.Hour(), s.at.Minute(), 0, 0, time.UTC)
}

func (s *BackupSchedule) dueID(now time.Time) string {
	slot := s.slot(now)
	if elapsed := now.Sub(slot); elapsed < 0 || elapsed >= scheduleGrace {
		return ""
	}
	return "scheduled-pangolin-" + slot.Format("20060102")
}

func (s *BackupSchedule) status(w http.ResponseWriter, r *http.Request) {
	type response struct {
		Enabled bool                     `json:"enabled"`
		AtUTC   string                   `json:"atUtc,omitempty"`
		NextUTC *time.Time               `json:"nextUtc,omitempty"`
		Latest  *state.StageArchiveEntry `json:"latest,omitempty"`
	}
	if s == nil {
		respondJSON(w, http.StatusOK, response{})
		return
	}
	latest, err := s.db.LatestScheduledArchive(r.Context())
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not read the latest scheduled archive")
		return
	}
	now := time.Now()
	next := s.slot(now)
	if !next.After(now) {
		next = next.AddDate(0, 0, 1)
	}
	respondJSON(w, http.StatusOK, response{Enabled: true, AtUTC: s.at.Format("15:04"), NextUTC: &next, Latest: latest})
}

// Run checks only today's slot; starting more than ten minutes late skips it.
// The reservation must be written before capture and is never replayed.
func (s *BackupSchedule) Run(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	var tried string
	for ctx.Err() == nil {
		now := time.Now()
		if id := s.dueID(now); id != "" && id != tried {
			done, err := s.capture(ctx, id, now)
			if err != nil {
				slog.Warn("scheduled backup could not be confirmed", "id", id)
			}
			if done {
				tried = id
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *BackupSchedule) capture(ctx context.Context, id string, now time.Time) (bool, error) {
	select {
	case s.archive.slot <- struct{}{}:
		defer func() { <-s.archive.slot }()
	default:
		return false, nil // manual capture is active; retry within the grace window
	}
	if err := s.db.ReserveStageArchive(ctx, id, now); err != nil {
		if errors.Is(err, state.ErrStageArchiveExists) {
			return true, nil
		}
		return false, fmt.Errorf("reserve scheduled archive: %w", err)
	}
	capture, cancel := context.WithTimeout(ctx, 10*time.Second)
	digest, err := s.captureArchive(capture, id)
	cancel()
	if err != nil {
		digest = ""
	}
	cleanup, done := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer done()
	finishErr := s.db.FinishStageArchive(cleanup, id, digest, time.Now())
	return true, errors.Join(err, finishErr)
}

func (s *BackupSchedule) captureArchive(ctx context.Context, id string) (string, error) {
	if !validArchiveDirectories(s.archive.config) {
		return "", errors.New("scheduled capture paths no longer available")
	}
	return s.archive.publish(ctx, id)
}
