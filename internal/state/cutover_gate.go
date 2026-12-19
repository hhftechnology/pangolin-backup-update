package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"time"
)

var approvalIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{15,63}$`)

var ErrCutoverApprovalInvalid = errors.New("cutover approval is missing, expired, mismatched, or already consumed")

type CutoverApproval struct {
	ApprovalID    string    `json:"approvalId"`
	DraftRevision int64     `json:"draftRevision"`
	PlanSHA256    string    `json:"planSha256"`
	ArchiveSHA256 string    `json:"archiveSha256"`
	ApprovedAt    time.Time `json:"approvedAt"`
	ExpiresAt     time.Time `json:"expiresAt"`
}

// IssueCutoverApproval records a bounded single-use approval row in SQLite (R-17).
func (s *Store) IssueCutoverApproval(ctx context.Context, approval CutoverApproval) (resultErr error) {
	if !approvalIDPattern.MatchString(approval.ApprovalID) || approval.DraftRevision <= 0 ||
		!archiveDigestPattern.MatchString(approval.PlanSHA256) || !archiveDigestPattern.MatchString(approval.ArchiveSHA256) ||
		approval.ApprovedAt.IsZero() || !approval.ExpiresAt.After(approval.ApprovedAt) ||
		approval.ExpiresAt.Sub(approval.ApprovedAt) > 30*time.Minute {
		return ErrCutoverApprovalInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin cutover approval: %w", err)
	}
	defer finishTx(tx, &resultErr)
	res, err := tx.ExecContext(ctx, `
	 INSERT INTO cutover_approvals (approval_id, draft_revision, plan_sha256, archive_sha256, approved_at, expires_at)
	 VALUES (?, ?, ?, ?, ?, ?)
	 ON CONFLICT(approval_id) DO NOTHING
	`, approval.ApprovalID, approval.DraftRevision, approval.PlanSHA256, approval.ArchiveSHA256,
		approval.ApprovedAt.Unix(), approval.ExpiresAt.Unix())
	if err != nil {
		return fmt.Errorf("write cutover approval: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil || n != 1 {
		return ErrCutoverApprovalInvalid
	}
	if err := s.writeAuditSubjectAt(ctx, tx, "cutover_approved", fmt.Sprintf("revision:%d", approval.DraftRevision), approval.ApprovedAt); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit cutover approval: %w", err)
	}
	return nil
}

// ConsumeCutoverApproval atomically marks an unconsumed, non-expired approval as used once (R-17).
func (s *Store) ConsumeCutoverApproval(ctx context.Context, approvalID string, draftRevision int64, planSHA256, archiveSHA256 string, now time.Time) error {
	if !approvalIDPattern.MatchString(approvalID) || draftRevision <= 0 ||
		!archiveDigestPattern.MatchString(planSHA256) || !archiveDigestPattern.MatchString(archiveSHA256) || now.IsZero() {
		return ErrCutoverApprovalInvalid
	}
	res, err := s.db.ExecContext(ctx, `
	 UPDATE cutover_approvals SET consumed_at = ?
	 WHERE approval_id = ? AND draft_revision = ? AND plan_sha256 = ? AND archive_sha256 = ?
	   AND consumed_at IS NULL AND approved_at <= ? AND expires_at > ?
	`, now.Unix(), approvalID, draftRevision, planSHA256, archiveSHA256, now.Unix(), now.Unix())
	if err != nil {
		return fmt.Errorf("consume cutover approval: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil || n != 1 {
		if errors.Is(err, sql.ErrNoRows) || n == 0 {
			return ErrCutoverApprovalInvalid
		}
		return err
	}
	return nil
}
