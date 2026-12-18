package state

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/rescueproof"
)

var ErrRetentionStateChanged = errors.New("retention state changed while verifying vault copies")

// RetentionSnapshot contains the scoped archive ledger and the latest
// same-scope proof. It never imports a file or represents backup contents.
type RetentionSnapshot struct {
	History      []StageArchiveEntry
	ReceiptID    string
	Receipt      rescueproof.Receipt
	PendingID    string
	PendingUntil int64
	StateToken   string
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
	ID, Digest        string
	MovedAt           time.Time
	ReturnToVault     bool
	DeleteQuarantined bool
}

// ReadRetentionSnapshot reads a point-in-time retention snapshot inside a
// short read transaction so slow vault file hashing can proceed without
// blocking SQLite writers (M-2).
func (s *Store) ReadRetentionSnapshot(ctx context.Context, scope, verifier string) (snapshot RetentionSnapshot, resultErr error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return RetentionSnapshot{}, fmt.Errorf("begin retention snapshot read: %w", err)
	}
	defer finishTx(tx, &resultErr)
	return loadRetentionSnapshot(ctx, tx, scope, verifier)
}

// CommitQuarantineRelocation verifies the snapshot's CAS token before
// executing `applyDiskMove` and recording provenance in a short transaction (M-2).
func (s *Store) CommitQuarantineRelocation(
	ctx context.Context,
	scope, verifier, expectedToken string,
	applyDiskMove func(RetentionSnapshot) (*QuarantineRelocation, error),
) (resultErr error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin quarantine commit: %w", err)
	}
	defer finishTx(tx, &resultErr)
	current, err := loadRetentionSnapshot(ctx, tx, scope, verifier)
	if err != nil {
		return err
	}
	if expectedToken != "" && current.StateToken != expectedToken {
		return ErrRetentionStateChanged
	}
	change, err := applyDiskMove(current)
	if err != nil || change == nil {
		return err
	}
	if err := s.recordQuarantineRelocation(ctx, tx, scope, *change); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit quarantine ledger: %w", err)
	}
	return nil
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
	state, err := loadRetentionSnapshot(ctx, tx, scope, verifier)
	if err != nil {
		return err
	}
	change, err := fn(state)
	if err != nil || change == nil {
		return err
	}
	if err := s.recordQuarantineRelocation(ctx, tx, scope, *change); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit quarantine ledger: %w", err)
	}
	return nil
}

func loadRetentionSnapshot(ctx context.Context, tx *sql.Tx, scope, verifier string) (RetentionSnapshot, error) {
	var history []StageArchiveEntry
	var err error
	if archiveDigestPattern.MatchString(scope) {
		history, err = readScopedSealedArchives(ctx, tx, scope)
	} else {
		history, err = readStageArchiveHistory(ctx, tx)
	}
	if err != nil {
		return RetentionSnapshot{}, err
	}
	id, receipt, err := readLatestRecoveryReceipt(ctx, tx, scope, verifier)
	if err != nil {
		return RetentionSnapshot{}, err
	}
	snapshot := RetentionSnapshot{History: history, ReceiptID: id, Receipt: receipt}
	err = tx.QueryRowContext(ctx, `SELECT stage_id, expires FROM pending_recovery_challenge WHERE scope = ?`, scope).
		Scan(&snapshot.PendingID, &snapshot.PendingUntil)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return RetentionSnapshot{}, fmt.Errorf("read pending recovery protection: %w", err)
	}
	snapshot.StateToken = computeRetentionStateToken(scope, verifier, snapshot)
	return snapshot, nil
}

func computeRetentionStateToken(scope, verifier string, snapshot RetentionSnapshot) string {
	type rowToken struct {
		ID          string
		Digest      string
		Protected   bool
		Quarantined int64
	}
	rows := make([]rowToken, 0, len(snapshot.History))
	for _, h := range snapshot.History {
		var q int64
		if h.QuarantinedAt != nil {
			q = h.QuarantinedAt.Unix()
		}
		rows = append(rows, rowToken{ID: h.ID, Digest: h.CiphertextSHA256, Protected: h.Protected, Quarantined: q})
	}
	raw, _ := json.Marshal(struct {
		Scope, Verifier, ReceiptID, ReceiptSig, PendingID string
		PendingUntil                                      int64
		Rows                                              []rowToken
	}{scope, verifier, snapshot.ReceiptID, snapshot.Receipt.Signature, snapshot.PendingID, snapshot.PendingUntil, rows})
	sum := sha256.Sum256(append([]byte("pabu:retention-state-token:v1\x00"), raw...))
	return hex.EncodeToString(sum[:])
}

func (s *Store) recordQuarantineRelocation(ctx context.Context, tx *sql.Tx, scope string, change QuarantineRelocation) error {
	if !ValidStageID(change.ID) || !archiveDigestPattern.MatchString(scope) || !archiveDigestPattern.MatchString(change.Digest) {
		return ErrIntegrity
	}
	now := change.MovedAt
	if now.IsZero() {
		now = time.Now()
	}
	if change.DeleteQuarantined {
		res, err := tx.ExecContext(ctx, `DELETE FROM archive_quarantine_ledger WHERE stage_id=? AND scope=? AND digest=?`,
			change.ID, scope, change.Digest)
		if err != nil {
			return fmt.Errorf("record quarantine deletion: %w", err)
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return errors.Join(ErrIntegrity, err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE stage_archive SET substatus='retired', reviewed_at=? WHERE stage_id=? AND retention_scope=? AND ciphertext_sha256=?`,
			now.UTC().Format(time.RFC3339Nano), change.ID, scope, change.Digest); err != nil {
			return fmt.Errorf("retire deleted quarantined archive: %w", err)
		}
		return s.writeAuditSubjectAt(ctx, tx, "quarantine_deleted", "", now)
	}
	if change.ReturnToVault {
		if _, err := tx.ExecContext(ctx, `DELETE FROM archive_quarantine_ledger WHERE stage_id=? AND scope=? AND digest=?`,
			change.ID, scope, change.Digest); err != nil {
			return fmt.Errorf("record return to vault: %w", err)
		}
		return s.writeAuditSubjectAt(ctx, tx, "archive_returned", "", now)
	}
	result, err := tx.ExecContext(ctx, `
	 INSERT INTO archive_quarantine_ledger (stage_id, scope, digest, moved_at)
	 SELECT stage_id, retention_scope, ciphertext_sha256, ? FROM stage_archive
	 WHERE stage_id = ? AND retention_scope = ? AND ciphertext_sha256 = ? AND status = 'sealed' AND substatus != 'retired'
	 ON CONFLICT(stage_id) DO UPDATE SET scope=excluded.scope, digest=excluded.digest, moved_at=excluded.moved_at
	`, now.Unix(), change.ID, scope, change.Digest)
	if err != nil {
		return fmt.Errorf("record quarantine relocation: %w", err)
	}
	count, err := result.RowsAffected()
	if err != nil || count != 1 {
		return errors.Join(ErrIntegrity, err)
	}
	return s.writeAuditSubjectAt(ctx, tx, "archive_quarantined", "", now)
}
