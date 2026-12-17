package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/rescueproof"
)

// RetentionSnapshot contains only the bounded archive ledger and the latest
// same-scope proof. It never imports a file or represents backup contents.
type RetentionSnapshot struct {
	History      []StageArchiveEntry
	ReceiptID    string
	Receipt      rescueproof.Receipt
	PendingID    string
	PendingUntil int64
}

// WithRetentionSnapshot holds the state's immediate SQLite transaction across
// a bounded local vault operation. Protection, new reservations and receipt
// replacement cannot interleave with the operation. The callback must not
// call Store again. Vault moves can be recovered from their on-disk location
// even if the process exits before the transaction closes.
func (s *Store) WithRetentionSnapshot(ctx context.Context, scope, verifier string, fn func(RetentionSnapshot) error) (resultErr error) {
	return s.withRetentionGuard(ctx, scope, verifier, func(snapshot RetentionSnapshot) (*QuarantineRelocation, error) {
		return nil, fn(snapshot)
	})
}

const quarantineLedgerSchema = `
 CREATE TABLE IF NOT EXISTS archive_quarantine_ledger (
  stage_id TEXT PRIMARY KEY REFERENCES stage_archive(stage_id) ON DELETE RESTRICT,
  scope TEXT NOT NULL CHECK(length(scope) = 64),
  digest TEXT NOT NULL CHECK(length(digest) = 64),
  moved_at INTEGER NOT NULL CHECK(moved_at > 0)
 ) STRICT;
 PRAGMA user_version = 15;
`

type QuarantineRelocation struct {
	ID, Digest    string
	MovedAt       time.Time
	ReturnToVault bool
}

// WithQuarantineRelocation records provenance only after a successful,
// synced move. If a crash lands between disk and DB, the archive is still
// reversible, but a later inspection with no trustworthy record holds it.
func (s *Store) WithQuarantineRelocation(ctx context.Context, scope, verifier string, fn func(RetentionSnapshot) (*QuarantineRelocation, error)) error {
	return s.withRetentionGuard(ctx, scope, verifier, fn)
}

func (s *Store) withRetentionGuard(ctx context.Context, scope, verifier string,
	fn func(RetentionSnapshot) (*QuarantineRelocation, error)) (resultErr error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin retention state guard: %w", err)
	}
	defer func() {
		if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			resultErr = errors.Join(resultErr, fmt.Errorf("release retention state guard: %w", err))
		}
	}()
	history, err := readStageArchiveHistory(ctx, tx)
	if err != nil {
		return err
	}
	id, receipt, err := readLatestRecoveryReceipt(ctx, tx, scope, verifier)
	if err != nil {
		return err
	}
	state := RetentionSnapshot{History: history, ReceiptID: id, Receipt: receipt}
	err = tx.QueryRowContext(ctx, `SELECT stage_id, expires FROM pending_recovery_challenge WHERE scope = ?`, scope).
		Scan(&state.PendingID, &state.PendingUntil)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("read pending recovery protection: %w", err)
	}
	change, err := fn(state)
	if err != nil || change == nil {
		return err
	}
	if err := recordQuarantineRelocation(ctx, tx, scope, *change); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit quarantine ledger: %w", err)
	}
	return nil
}

func recordQuarantineRelocation(ctx context.Context, tx *sql.Tx, scope string, change QuarantineRelocation) error {
	if !ValidStageID(change.ID) || !archiveDigestPattern.MatchString(scope) || !archiveDigestPattern.MatchString(change.Digest) {
		return ErrIntegrity
	}
	if change.ReturnToVault {
		if _, err := tx.ExecContext(ctx, `DELETE FROM archive_quarantine_ledger WHERE stage_id=? AND scope=? AND digest=?`,
			change.ID, scope, change.Digest); err != nil {
			return fmt.Errorf("record return to vault: %w", err)
		}
		return nil
	}
	result, err := tx.ExecContext(ctx, `
	 INSERT INTO archive_quarantine_ledger (stage_id, scope, digest, moved_at)
	 SELECT stage_id, retention_scope, ciphertext_sha256, ? FROM stage_archive
	 WHERE stage_id = ? AND retention_scope = ? AND ciphertext_sha256 = ? AND status = 'sealed'
	 ON CONFLICT(stage_id) DO UPDATE SET scope=excluded.scope, digest=excluded.digest, moved_at=excluded.moved_at
	`, change.MovedAt.Unix(), change.ID, scope, change.Digest)
	if err != nil {
		return fmt.Errorf("record quarantine relocation: %w", err)
	}
	count, err := result.RowsAffected()
	if err != nil || count != 1 {
		return errors.Join(ErrIntegrity, err)
	}
	return nil
}
