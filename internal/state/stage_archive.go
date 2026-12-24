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
	Substatus        string     `json:"substatus,omitempty"`
	StartedAt        time.Time  `json:"startedAt"`
	FinishedAt       *time.Time `json:"finishedAt,omitempty"`
	ReviewedAt       *time.Time `json:"reviewedAt,omitempty"`
	CiphertextSHA256 string     `json:"ciphertextSHA256,omitempty"`
	// Failure is the CaptureFailures reason of an unconfirmed attempt that
	// ended with a known error. It is empty for an interrupted attempt.
	Failure string `json:"failure,omitempty"`
}

type StageArchiveEntry struct {
	ID string `json:"stageId"`
	StageArchive
	Protected      bool       `json:"protected,omitempty"`
	RetentionScope string     `json:"-"`
	QuarantinedAt  *time.Time `json:"-"`
}

const archiveEntrySelect = `
 SELECT a.stage_id, a.status, a.substatus, a.started_at, a.finished_at, a.reviewed_at, a.ciphertext_sha256,
   EXISTS(SELECT 1 FROM stage_archive_protection p WHERE p.stage_id = a.stage_id AND p.ciphertext_sha256 = a.ciphertext_sha256), a.retention_scope,
   (SELECT q.moved_at FROM archive_quarantine_ledger q WHERE q.stage_id=a.stage_id AND q.scope=a.retention_scope AND q.digest=a.ciphertext_sha256),
   a.failure
 FROM stage_archive a`

func (s *Store) StageArchive(ctx context.Context, id string) (*StageArchive, error) {
	value, err := s.StageArchiveEntryByID(ctx, id)
	if err != nil || value == nil {
		return nil, err
	}
	return &value.StageArchive, nil
}

// StageArchiveEntryByID loads a single archive row with protection, scope, and
// quarantine metadata without clipping to the 30-row UI window (H-1).
func (s *Store) StageArchiveEntryByID(ctx context.Context, id string) (*StageArchiveEntry, error) {
	if !ValidStageID(id) {
		return nil, nil
	}
	entry, err := scanArchiveEntry(s.db.QueryRowContext(ctx, archiveEntrySelect+" WHERE a.stage_id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &entry, nil
}

type archiveScanner interface {
	Scan(...any) error
}

func readArchiveRow(row archiveScanner, extra ...any) (StageArchiveEntry, error) {
	var value StageArchiveEntry
	var started, substatus string
	var finished, reviewed, digest sql.NullString
	if err := row.Scan(append([]any{&value.ID, &value.Status, &substatus, &started, &finished, &reviewed, &digest}, extra...)...); err != nil {
		return value, fmt.Errorf("read stage archive state: %w", err)
	}
	value.Substatus = substatus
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
	if reviewed.Valid {
		stamp, err := time.Parse(time.RFC3339Nano, reviewed.String)
		if err != nil {
			return value, fmt.Errorf("parse stage archive review stamp: %w", err)
		}
		value.ReviewedAt = &stamp
	}
	if digest.Valid {
		if value.Status != "sealed" || !archiveDigestPattern.MatchString(digest.String) {
			return value, ErrIntegrity
		}
		value.CiphertextSHA256 = digest.String
	}
	return value, nil
}

func scanArchiveEntry(row archiveScanner) (StageArchiveEntry, error) {
	var protected bool
	var scope sql.NullString
	var moved sql.NullInt64
	var failure string
	entry, err := readArchiveRow(row, &protected, &scope, &moved, &failure)
	if err != nil {
		return StageArchiveEntry{}, err
	}
	entry.Failure = failure
	entry.Protected = protected
	entry.RetentionScope = scope.String
	if moved.Valid {
		stamp := time.Unix(moved.Int64, 0).UTC()
		entry.QuarantinedAt = &stamp
	}
	return entry, nil
}

const StageArchiveHistoryLimit = 30

// StageArchiveHistory returns the newest bounded window merged with any older
// protected or quarantined copies so those items never fall out of view (H-1).
func (s *Store) StageArchiveHistory(ctx context.Context) ([]StageArchiveEntry, error) {
	return readStageArchiveHistory(ctx, s.db)
}

// ScopedSealedArchives returns every non-retired sealed archive in scope (H-1).
func (s *Store) ScopedSealedArchives(ctx context.Context, scope string) ([]StageArchiveEntry, error) {
	return readScopedSealedArchives(ctx, s.db, scope)
}

type archiveQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func readStageArchiveHistory(ctx context.Context, q archiveQueryer) (entries []StageArchiveEntry, resultErr error) {
	return queryArchiveEntries(ctx, q, archiveEntrySelect+`
	 WHERE a.stage_id IN (
	  SELECT recent.stage_id FROM stage_archive recent ORDER BY coalesce(recent.seq, recent.rowid) DESC, recent.rowid DESC LIMIT ?
	 )
	 OR EXISTS(SELECT 1 FROM stage_archive_protection p WHERE p.stage_id = a.stage_id AND p.ciphertext_sha256 = a.ciphertext_sha256)
	 OR EXISTS(SELECT 1 FROM archive_quarantine_ledger ql WHERE ql.stage_id = a.stage_id AND ql.scope = a.retention_scope AND ql.digest = a.ciphertext_sha256)
	 ORDER BY coalesce(a.seq, a.rowid) DESC, a.rowid DESC
	`, StageArchiveHistoryLimit)
}

func readScopedSealedArchives(ctx context.Context, q archiveQueryer, scope string) ([]StageArchiveEntry, error) {
	if !archiveDigestPattern.MatchString(scope) {
		return []StageArchiveEntry{}, nil
	}
	return queryArchiveEntries(ctx, q, archiveEntrySelect+`
	 WHERE a.retention_scope = ? AND a.status = 'sealed' AND a.substatus != 'retired'
	 ORDER BY coalesce(a.seq, a.rowid) DESC, a.rowid DESC
	`, scope)
}

func queryArchiveEntries(ctx context.Context, q archiveQueryer, query string, args ...any) (entries []StageArchiveEntry, resultErr error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("read stage archive history: %w", err)
	}
	defer func() { resultErr = errors.Join(resultErr, rows.Close()) }()
	entries = make([]StageArchiveEntry, 0)
	for rows.Next() {
		entry, err := scanArchiveEntry(rows)
		if err != nil {
			return nil, err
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
	 INSERT INTO stage_archive (stage_id, status, started_at, retention_scope, seq)
	 VALUES (?, 'reserved', ?, nullif(?, ''), coalesce((SELECT max(seq) FROM stage_archive), 0) + 1)
	 ON CONFLICT(stage_id) DO NOTHING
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

func (s *Store) FinishStageArchive(ctx context.Context, id string, ciphertextSHA256 string, now time.Time) error {
	return s.FinishStageArchiveWithCleanup(ctx, id, ciphertextSHA256, false, now)
}

// FinishStageArchiveWithCleanup records a sealed digest even when post-publish
// temporary file cleanup raised a warning, setting substatus='cleanup_warning' (B-7).
func (s *Store) FinishStageArchiveWithCleanup(ctx context.Context, id string, ciphertextSHA256 string, cleanupWarning bool, now time.Time) error {
	return s.FinishStageArchiveResult(ctx, id, ciphertextSHA256, cleanupWarning, "", now)
}

// FinishStageArchiveResult records an attempt's result. A failed attempt
// (no digest) may carry one of CaptureFailures, which is stored on the
// attempt and as the subject of its backup_unconfirmed audit event.
func (s *Store) FinishStageArchiveResult(ctx context.Context, id string, ciphertextSHA256 string, cleanupWarning bool, failure string, now time.Time) (resultErr error) {
	if !ValidStageID(id) || now.IsZero() || (failure != "" && (ciphertextSHA256 != "" || !ValidCaptureFailure(failure))) {
		return errors.New("invalid stage archive completion")
	}
	status, substatus := "unconfirmed", ""
	var digest any
	if ciphertextSHA256 != "" {
		if !archiveDigestPattern.MatchString(ciphertextSHA256) {
			return errors.New("invalid archive ciphertext digest")
		}
		status, digest = "sealed", ciphertextSHA256
		if cleanupWarning {
			substatus = "cleanup_warning"
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin archive completion: %w", err)
	}
	defer finishTx(tx, &resultErr)
	result, err := tx.ExecContext(ctx, `
	 UPDATE stage_archive SET status = ?, substatus = ?, finished_at = ?, ciphertext_sha256 = ?, failure = ? WHERE stage_id = ? AND status = 'reserved'
	`, status, substatus, now.UTC().Format(time.RFC3339Nano), digest, failure, id)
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
	if err := s.writeAuditSubjectAt(ctx, tx, action, failure, now); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit archive completion: %w", err)
	}
	return nil
}
