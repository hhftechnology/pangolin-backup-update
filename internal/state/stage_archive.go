package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"time"
)

const stageArchiveSchema = `
 CREATE TABLE stage_archive (
  stage_id TEXT PRIMARY KEY CHECK(length(stage_id) BETWEEN 1 AND 63),
  status TEXT NOT NULL CHECK(status IN ('reserved','sealed','unconfirmed')),
  started_at TEXT NOT NULL,
  finished_at TEXT,
  CHECK((finished_at IS NULL) = (status = 'reserved'))
 ) STRICT;
`

const backupAuditSchema = `
 ALTER TABLE audit_history RENAME TO audit_history_v6;
 CREATE TABLE audit_history (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  occurred_at TEXT NOT NULL,
  action TEXT NOT NULL CHECK(action IN (
   'settings_updated','host_added','host_updated','host_deleted','domain_added','domain_updated','domain_deleted',
   'backup_sealed','backup_unconfirmed','scheduled_backup_sealed','scheduled_backup_unconfirmed'
  ))
 ) STRICT;
 INSERT INTO audit_history (id, occurred_at, action) SELECT id, occurred_at, action FROM audit_history_v6 ORDER BY id;
 DROP TABLE audit_history_v6;
`

var stageIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)
var archiveDigestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
var ErrStageArchiveExists = errors.New("this stage already has a recorded attempt")

func ValidStageID(id string) bool { return stageIDPattern.MatchString(id) }

type StageArchive struct {
	Status           string     `json:"status"`
	StartedAt        time.Time  `json:"startedAt"`
	FinishedAt       *time.Time `json:"finishedAt,omitempty"`
	CiphertextSHA256 string     `json:"ciphertextSHA256,omitempty"`
}

type StageArchiveEntry struct {
	ID string `json:"stageId"`
	StageArchive
	Protected      bool       `json:"protected,omitempty"`
	RetentionScope string     `json:"-"`
	QuarantinedAt  *time.Time `json:"-"`
}

func (s *Store) StageArchive(ctx context.Context, id string) (*StageArchive, error) {
	value, err := readArchiveRow(s.db.QueryRowContext(ctx,
		"SELECT stage_id, status, started_at, finished_at, ciphertext_sha256 FROM stage_archive WHERE stage_id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &value.StageArchive, nil
}

type archiveScanner interface {
	Scan(...any) error
}

func readArchiveRow(row archiveScanner, extra ...any) (StageArchiveEntry, error) {
	var value StageArchiveEntry
	var started string
	var finished, digest sql.NullString
	if err := row.Scan(append([]any{&value.ID, &value.Status, &started, &finished, &digest}, extra...)...); err != nil {
		return value, fmt.Errorf("read stage archive state: %w", err)
	}
	var err error
	value.StartedAt, err = time.Parse(time.RFC3339Nano, started)
	if err != nil {
		return value, fmt.Errorf("parse stage archive start: %w", err)
	}
	if finished.Valid {
		stamp, err := time.Parse(time.RFC3339Nano, finished.String)
		if err != nil {
			return value, fmt.Errorf("parse stage archive completion: %w", err)
		}
		value.FinishedAt = &stamp
	}
	if digest.Valid {
		if value.Status != "sealed" || !archiveDigestPattern.MatchString(digest.String) {
			return value, ErrIntegrity
		}
		value.CiphertextSHA256 = digest.String
	}
	return value, nil
}

const StageArchiveHistoryLimit = 30

// StageArchiveHistory is a bounded event list, not evidence that older files still exist.
func (s *Store) StageArchiveHistory(ctx context.Context) ([]StageArchiveEntry, error) {
	return readStageArchiveHistory(ctx, s.db)
}

type archiveQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func readStageArchiveHistory(ctx context.Context, q archiveQueryer) (entries []StageArchiveEntry, resultErr error) {
	rows, err := q.QueryContext(ctx, `
	 SELECT a.stage_id, a.status, a.started_at, a.finished_at, a.ciphertext_sha256,
	   EXISTS(SELECT 1 FROM stage_archive_protection p WHERE p.stage_id = a.stage_id AND p.ciphertext_sha256 = a.ciphertext_sha256), a.retention_scope,
	   (SELECT q.moved_at FROM archive_quarantine_ledger q WHERE q.stage_id=a.stage_id AND q.scope=a.retention_scope AND q.digest=a.ciphertext_sha256)
	 FROM stage_archive a ORDER BY a.rowid DESC LIMIT ?
	`, StageArchiveHistoryLimit)
	if err != nil {
		return nil, fmt.Errorf("read stage archive history: %w", err)
	}
	defer func() { resultErr = errors.Join(resultErr, rows.Close()) }()
	entries = make([]StageArchiveEntry, 0)
	for rows.Next() {
		var protected bool
		var scope sql.NullString
		var moved sql.NullInt64
		entry, err := readArchiveRow(rows, &protected, &scope, &moved)
		if err != nil {
			return nil, err
		}
		entry.Protected = protected
		entry.RetentionScope = scope.String
		if moved.Valid {
			stamp := time.Unix(moved.Int64, 0).UTC()
			entry.QuarantinedAt = &stamp
		}
		entries = append(entries, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read stage archive history rows: %w", err)
	}
	return entries, nil
}

func (s *Store) ReserveStageArchive(ctx context.Context, id string, now time.Time) error {
	return s.ReserveScopedStageArchive(ctx, id, now, "")
}

func (s *Store) ReserveScopedStageArchive(ctx context.Context, id string, now time.Time, scope string) error {
	if !ValidStageID(id) || now.IsZero() || (scope != "" && !archiveDigestPattern.MatchString(scope)) {
		return errors.New("invalid stage archive reservation")
	}
	result, err := s.db.ExecContext(ctx, `
	 INSERT INTO stage_archive (stage_id, status, started_at, retention_scope)
	 VALUES (?, 'reserved', ?, nullif(?, '')) ON CONFLICT(stage_id) DO NOTHING
	`, id, now.UTC().Format(time.RFC3339Nano), scope)
	if err != nil {
		return fmt.Errorf("reserve stage archive: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read stage archive reservation result: %w", err)
	}
	if rows == 0 {
		return ErrStageArchiveExists
	}
	return nil
}

func (s *Store) FinishStageArchive(ctx context.Context, id string, ciphertextSHA256 string, now time.Time) (resultErr error) {
	if !ValidStageID(id) || now.IsZero() {
		return errors.New("invalid stage archive completion")
	}
	status := "unconfirmed"
	var digest any
	if ciphertextSHA256 != "" {
		if !archiveDigestPattern.MatchString(ciphertextSHA256) {
			return errors.New("invalid archive ciphertext digest")
		}
		status, digest = "sealed", ciphertextSHA256
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin archive completion: %w", err)
	}
	defer finishTx(tx, &resultErr)
	result, err := tx.ExecContext(ctx, `
	 UPDATE stage_archive SET status = ?, finished_at = ?, ciphertext_sha256 = ? WHERE stage_id = ? AND status = 'reserved'
	`, status, now.UTC().Format(time.RFC3339Nano), digest, id)
	if err != nil {
		return fmt.Errorf("record archive result: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read archive completion result: %w", err)
	}
	if rows != 1 {
		return errors.New("archive reservation is not active")
	}
	action := "backup_" + status
	if IsScheduledArchiveID(id) {
		action = "scheduled_" + action
	}
	if err := writeAuditAt(ctx, tx, action, now); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit archive completion: %w", err)
	}
	return nil
}
