package state

import (
	"context"
	"errors"
	"regexp"
)

const scheduledIDGlob = "scheduled-pangolin-[0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]*"

var scheduledIDPattern = regexp.MustCompile(`^scheduled-pangolin-[0-9]{8}(?:-r[2-9])?$`)
var scheduledBaseIDPattern = regexp.MustCompile(`^scheduled-pangolin-[0-9]{8}$`)

// IsScheduledArchiveID identifies the namespace owned by the backup scheduler,
// including bounded same-slot retry suffixes (-r2..-r9).
func IsScheduledArchiveID(id string) bool { return scheduledIDPattern.MatchString(id) }

func IsScheduledSlotBaseID(id string) bool { return scheduledBaseIDPattern.MatchString(id) }

func (s *Store) LatestScheduledArchive(ctx context.Context) (*StageArchiveEntry, error) {
	rows, err := queryArchiveEntries(ctx, s.db, archiveEntrySelect+`
	 WHERE a.stage_id GLOB ? ORDER BY coalesce(a.seq, a.rowid) DESC, a.rowid DESC LIMIT 5
	`, scheduledIDGlob)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		if IsScheduledArchiveID(rows[i].ID) {
			return &rows[i], nil
		}
	}
	return nil, nil
}

// ScheduledSlotAttempts returns all recorded attempts for a daily slot base ID
// (baseID and baseID-r2..r9) ordered oldest-to-newest (M-8).
func (s *Store) ScheduledSlotAttempts(ctx context.Context, baseID string) ([]StageArchiveEntry, error) {
	if !IsScheduledSlotBaseID(baseID) {
		return nil, errors.New("invalid scheduled slot base ID")
	}
	rows, err := queryArchiveEntries(ctx, s.db, archiveEntrySelect+`
	 WHERE a.stage_id = ? OR a.stage_id GLOB ?
	 ORDER BY coalesce(a.seq, a.rowid) ASC, a.rowid ASC
	`, baseID, baseID+"-r[2-9]")
	if err != nil {
		return nil, err
	}
	out := make([]StageArchiveEntry, 0, len(rows))
	for _, row := range rows {
		if IsScheduledArchiveID(row.ID) {
			out = append(out, row)
		}
	}
	return out, nil
}
