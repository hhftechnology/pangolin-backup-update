package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

const automaticUpdateSchema = `
 CREATE TABLE automatic_update (
  id INTEGER PRIMARY KEY CHECK(id = 1),
  installed TEXT NOT NULL CHECK(length(installed) BETWEEN 5 AND 62),
  attempted INTEGER NOT NULL CHECK(attempted > 0),
  outcome TEXT NOT NULL CHECK(outcome IN ('pending','succeeded','unavailable','rate_limited')),
  verified INTEGER,
  latest_tag TEXT,
  comparison TEXT CHECK(comparison IN ('current','update_available','installed_ahead')),
  CHECK((verified IS NULL) = (latest_tag IS NULL) AND (verified IS NULL) = (comparison IS NULL)),
  CHECK(verified IS NULL OR (verified > 0 AND length(latest_tag) BETWEEN 5 AND 63)),
  CHECK(outcome != 'succeeded' OR verified IS NOT NULL)
 ) STRICT;
`

const updateNoticeSchema = `
 ALTER TABLE automatic_update ADD COLUMN last_notice TEXT NOT NULL DEFAULT '' CHECK(length(last_notice) <= 140);

 ALTER TABLE audit_history RENAME TO audit_history_v11;
 CREATE TABLE audit_history (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  occurred_at TEXT NOT NULL,
  action TEXT NOT NULL CHECK(action IN (
   'settings_updated','host_added','host_updated','host_deleted','domain_added','domain_updated','domain_deleted',
   'backup_sealed','backup_unconfirmed','scheduled_backup_sealed','scheduled_backup_unconfirmed', 'release_update_available', 'release_check_unavailable'
  ))
 ) STRICT;
 INSERT INTO audit_history (id, occurred_at, action) SELECT id, occurred_at, action FROM audit_history_v11 ORDER BY id;
 DROP TABLE audit_history_v11;
 PRAGMA user_version = 12;
`

const (
	UpdatePending          = "pending"
	UpdateSucceeded        = "succeeded"
	UpdateUnavailable      = "unavailable"
	UpdateRateLimited      = "rate_limited"
	AutomaticUpdateCadence = 24 * time.Hour
)

type AutomaticUpdate struct {
	Installed string
	Attempted time.Time
	Outcome   string
	Success   *AutomaticUpdateSuccess
}

type AutomaticUpdateSuccess struct {
	Verified   time.Time `json:"verified"`
	Tag        string    `json:"tag"`
	Comparison string    `json:"status"`
}

func (s *Store) AutomaticUpdate(ctx context.Context) (*AutomaticUpdate, error) {
	var status AutomaticUpdate
	var at int64
	var verified sql.NullInt64
	var tag, comparison sql.NullString
	err := s.db.QueryRowContext(ctx, `
	 SELECT installed, attempted, outcome, verified, latest_tag, comparison FROM automatic_update WHERE id = 1
	`).Scan(&status.Installed, &at, &status.Outcome, &verified, &tag, &comparison)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read automatic update status: %w", err)
	}
	status.Attempted = time.Unix(at, 0).UTC()
	if verified.Valid {
		status.Success = &AutomaticUpdateSuccess{Verified: time.Unix(verified.Int64, 0).UTC(), Tag: tag.String, Comparison: comparison.String}
	}
	return &status, nil
}

// ReserveAutomaticUpdate limits upstream reads globally, even if the enrolled
// version changed. Persist the reservation before attempting the upstream read.
func (s *Store) ReserveAutomaticUpdate(ctx context.Context, installed string, now time.Time) (bool, error) {
	result, err := s.db.ExecContext(ctx, `
	 INSERT INTO automatic_update(id, installed, attempted, outcome) VALUES (1, ?, ?, 'pending')
	 ON CONFLICT(id) DO UPDATE SET
	  installed = excluded.installed, attempted = excluded.attempted, outcome = 'pending',
	  verified = CASE WHEN automatic_update.installed = excluded.installed THEN automatic_update.verified END,
	  latest_tag = CASE WHEN automatic_update.installed = excluded.installed THEN automatic_update.latest_tag END,
	  comparison = CASE WHEN automatic_update.installed = excluded.installed THEN automatic_update.comparison END
	 WHERE automatic_update.attempted <= ?
	`, installed, now.Unix(), now.Add(-AutomaticUpdateCadence).Unix())
	if err != nil {
		return false, fmt.Errorf("reserve automatic update check: %w", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("read update reservation result: %w", err)
	}
	return count == 1, nil
}

func (s *Store) FinishAutomaticUpdate(ctx context.Context, installed string, attempt time.Time, outcome string, observation *AutomaticUpdateSuccess) (resultErr error) {
	var verified any
	var tag any
	var comparison any
	switch outcome {
	case UpdateSucceeded:
		if observation == nil {
			return errors.New("successful check requires a verified comparison")
		}
		verified, tag, comparison = observation.Verified.Unix(), observation.Tag, observation.Comparison
	case UpdateRateLimited, UpdateUnavailable:
		if observation != nil {
			return errors.New("unsuccessful check cannot record a comparison")
		}
	default:
		return errors.New("unsupported automatic update outcome")
	}
	notice, action := "", ""
	if observation != nil && observation.Comparison == "update_available" {
		notice, action = "available:"+installed+":"+observation.Tag, "release_update_available"
	} else if outcome != UpdateSucceeded {
		notice, action = "unavailable", "release_check_unavailable"
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin automatic update completion: %w", err)
	}
	defer finishTx(tx, &resultErr)
	var prior string
	if err := tx.QueryRowContext(ctx, "SELECT last_notice FROM automatic_update WHERE id = 1").Scan(&prior); err != nil {
		return fmt.Errorf("read previous release notice: %w", err)
	}
	result, err := tx.ExecContext(ctx, `
	 UPDATE automatic_update SET outcome = ?, last_notice = ?,
	  verified = coalesce(?, verified), latest_tag = coalesce(?, latest_tag), comparison = coalesce(?, comparison)
	 WHERE id = 1 AND installed = ? AND attempted = ? AND outcome = 'pending'
	`, outcome, notice, verified, tag, comparison, installed, attempt.Unix())
	if err != nil {
		return fmt.Errorf("record automatic update result: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read automatic update completion result: %w", err)
	}
	if rows != 1 {
		return errors.New("automatic update reservation is no longer active")
	}
	if action != "" && notice != prior {
		if err := s.writeAudit(ctx, tx, action); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit automatic update completion: %w", err)
	}
	return nil
}
