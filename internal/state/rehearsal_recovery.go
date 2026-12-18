package state

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/rescueproof"
)

// RehearsalRecoveryReference records the isolated copy the operator selected,
// not provenance from either VPS or current cutover evidence.
type RehearsalRecoveryReference struct {
	BackupID          string `json:"backupId"`
	CiphertextSHA256  string `json:"ciphertextSha256"`
	StageJobID        string `json:"stageJobId"`
	StageReviewSHA256 string `json:"stageReviewSha256"`
	Profile           string `json:"profile"`
	CompletedAt       int64  `json:"completedAt"`
}

// BindRehearsalRecovery stores a reference in the exact saved draft. The caller
// verifies the receipt signature and vault copy. We re-read the same receipt,
// scope, enrolled vault and full inventory inside the write transaction.
func (s *Store) BindRehearsalRecovery(ctx context.Context, expected int64, scope, verifier, backupID string, verified rescueproof.Receipt, now time.Time) (errOut error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin rehearsal recovery binding: %w", err)
	}
	defer finishTx(tx, &errOut)
	draft, err := readRehearsal(ctx, tx)
	if err != nil {
		return err
	}
	if draft == nil || draft.Stale || draft.Revision != expected {
		return ErrRehearsalRevision
	}
	currentID, receipt, err := readLatestRecoveryReceipt(ctx, tx, scope, verifier)
	if err != nil {
		return err
	}
	if !ValidStageID(backupID) || currentID != backupID || receipt != verified || !receipt.Challenge.StageBound() ||
		!receipt.Challenge.ValidAt(time.Unix(receipt.CompletedAt, 0)) || receipt.Profile != receipt.Challenge.RequiredProfile() ||
		!RecentRehearsalRecovery(now, receipt) {
		return ErrRecoveryChallengeChanged
	}
	reference := RehearsalRecoveryReference{BackupID: backupID, CiphertextSHA256: receipt.Challenge.ArchiveSHA256,
		StageJobID: receipt.Challenge.StageJobID, StageReviewSHA256: receipt.Challenge.StageReviewSHA256,
		Profile: receipt.Profile, CompletedAt: receipt.CompletedAt}
	if draft.RecoveryReference != nil {
		if *draft.RecoveryReference == reference {
			return nil
		}
		return ErrRehearsalRevision
	}
	draft.RecoveryReference = &reference
	payload, err := json.Marshal(draft.RehearsalSnapshot)
	if err != nil {
		return fmt.Errorf("encode rehearsal recovery binding: %w", err)
	}
	if _, err := tx.ExecContext(ctx, "UPDATE rehearsal_draft SET snapshot = ? WHERE id = 1 AND revision = ?", payload, expected); err != nil {
		return fmt.Errorf("write rehearsal recovery binding: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit rehearsal recovery binding: %w", err)
	}
	return nil
}

func RecentRehearsalRecovery(now time.Time, receipt rescueproof.Receipt) bool {
	age := now.Sub(time.Unix(receipt.CompletedAt, 0))
	return receipt.CompletedAt > 0 && age >= 0 && age < 2*time.Hour
}
