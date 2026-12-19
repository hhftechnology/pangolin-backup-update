package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

const scheduledReplicaSchema = `
 CREATE TABLE scheduled_archive_replicas (
  stage_id TEXT PRIMARY KEY REFERENCES stage_archive(stage_id) ON DELETE CASCADE,
  enrollment TEXT NOT NULL CHECK(length(enrollment) = 64),
  digest TEXT NOT NULL CHECK(length(digest) = 64),
  status TEXT NOT NULL CHECK(status IN ('verified', 'unconfirmed')),
  checked_at TEXT NOT NULL
 ) STRICT;
 PRAGMA user_version = 16;
`

type ScheduledArchiveReplica struct {
	Status    string `json:"status"`
	CheckedAt string `json:"checkedAt,omitempty"`
}

// RecordScheduledArchiveReplica never alters the primary backup result or
// permits a completed slot to be replayed.
func (s *Store) RecordScheduledArchiveReplica(ctx context.Context, id, scope, digest, enrollment string, verified bool, now time.Time) error {
	if !IsScheduledArchiveID(id) || !archiveDigestPattern.MatchString(scope) ||
		!archiveDigestPattern.MatchString(enrollment) || !archiveDigestPattern.MatchString(digest) {
		return errors.New("invalid scheduled replica identity")
	}
	status := "unconfirmed"
	if verified {
		status = "verified"
	}
	res, err := s.db.ExecContext(ctx, `
	 INSERT INTO scheduled_archive_replicas (stage_id, enrollment, digest, status, checked_at)
	 SELECT stage_id, ?, ciphertext_sha256, ?, ? FROM stage_archive
	  WHERE stage_id = ? AND status = 'sealed' AND retention_scope = ? AND ciphertext_sha256 = ?
	 ON CONFLICT(stage_id) DO NOTHING
	`, enrollment, status, now.UTC().Format(time.RFC3339Nano), id, scope, digest)
	if err != nil {
		return fmt.Errorf("record scheduled replica result: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("check scheduled replica result: %w", err)
	}
	if n != 1 {
		return errors.New("scheduled replica identity changed or was already recorded")
	}
	return nil
}

func (s *Store) ScheduledArchiveReplica(ctx context.Context, id, scope, enrollment string) (ScheduledArchiveReplica, error) {
	result := ScheduledArchiveReplica{Status: "unconfirmed"}
	err := s.db.QueryRowContext(ctx, `
	 SELECT r.status, r.checked_at FROM scheduled_archive_replicas r
	  JOIN stage_archive a ON a.stage_id = r.stage_id AND a.ciphertext_sha256 = r.digest
	  WHERE a.stage_id = ? AND a.status = 'sealed' AND a.retention_scope = ? AND r.enrollment = ?
	`, id, scope, enrollment).Scan(&result.Status, &result.CheckedAt)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return ScheduledArchiveReplica{}, fmt.Errorf("read scheduled replica result: %w", err)
	}
	return result, nil
}
