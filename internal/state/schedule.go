package state

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
)

const scheduledIDGlob = "scheduled-pangolin-[0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]"

var scheduledIDPattern = regexp.MustCompile(`^scheduled-pangolin-[0-9]{8}$`)

// IsScheduledArchiveID identifies the namespace owned by the daily schedule.
func IsScheduledArchiveID(id string) bool { return scheduledIDPattern.MatchString(id) }

func (s *Store) LatestScheduledArchive(ctx context.Context) (*StageArchiveEntry, error) {
	entry, err := readArchiveRow(s.db.QueryRowContext(ctx, `
	 SELECT stage_id, status, started_at, finished_at, ciphertext_sha256
	 FROM stage_archive WHERE stage_id GLOB ? ORDER BY stage_id DESC LIMIT 1
	`, scheduledIDGlob))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &entry, nil
}
