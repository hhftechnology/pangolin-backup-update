package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/hhftechnology/pangolin-backup-update/internal/rescueproof"
)

// RetentionSnapshot contains only the bounded archive ledger and the latest
// same-scope proof. It never imports a file or represents backup contents.
type RetentionSnapshot struct {
	History   []StageArchiveEntry
	ReceiptID string
	Receipt   rescueproof.Receipt
}

// WithRetentionSnapshot holds the state's immediate SQLite transaction across
// a bounded local vault operation. Protection, new reservations and receipt
// replacement cannot interleave with the operation. The callback must not
// call Store again. Vault moves can be recovered from their on-disk location
// even if the process exits before the transaction closes.
func (s *Store) WithRetentionSnapshot(ctx context.Context, scope, verifier string, fn func(RetentionSnapshot) error) (resultErr error) {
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
	return fn(RetentionSnapshot{History: history, ReceiptID: id, Receipt: receipt})
}
