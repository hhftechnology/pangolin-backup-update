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

const recoveryReceiptSchema = `
 CREATE TABLE pending_recovery_challenge (
  singleton INTEGER PRIMARY KEY CHECK(singleton = 1),
  stage_id TEXT NOT NULL REFERENCES stage_archive(stage_id) ON DELETE RESTRICT,
  verifier TEXT NOT NULL CHECK(length(verifier) = 64),
  nonce TEXT NOT NULL CHECK(length(nonce) = 64),
  scope TEXT NOT NULL CHECK(length(scope) = 64),
  digest TEXT NOT NULL CHECK(length(digest) = 64),
  issued INTEGER NOT NULL,
  expires INTEGER NOT NULL CHECK(expires > issued AND expires - issued <= 1200)
 ) STRICT;
 CREATE TABLE latest_recovery_receipt (
  singleton INTEGER PRIMARY KEY CHECK(singleton = 1),
  stage_id TEXT NOT NULL REFERENCES stage_archive(stage_id) ON DELETE RESTRICT,
  verifier TEXT NOT NULL CHECK(length(verifier) = 64),
  receipt TEXT NOT NULL CHECK(length(receipt) BETWEEN 1 AND 1024)
 ) STRICT;
`

var ErrRecoveryChallengeChanged = errors.New("recovery challenge expired, changed, or was already used")

// IssueRecoveryChallenge keeps one current challenge, replacing an expired
// challenge or one from an old enrollment. It never changes a backup file.
func (s *Store) IssueRecoveryChallenge(ctx context.Context, id, verifier string, c rescueproof.Challenge, now time.Time) error {
	return s.issueRecoveryChallenge(ctx, id, verifier, c, now, false)
}

// ReplaceRecoveryChallenge explicitly replaces an unused active recovery
// challenge when the operator changes backup or CrowdSec profile (C-13).
func (s *Store) ReplaceRecoveryChallenge(ctx context.Context, id, verifier string, c rescueproof.Challenge, now time.Time) error {
	return s.issueRecoveryChallenge(ctx, id, verifier, c, now, true)
}

func (s *Store) issueRecoveryChallenge(ctx context.Context, id, verifier string, c rescueproof.Challenge, now time.Time, forceReplace bool) error {
	if !ValidStageID(id) || !archiveDigestPattern.MatchString(verifier) || !c.ValidAt(now) {
		return ErrRecoveryChallengeChanged
	}
	whereClause := `WHERE pending_recovery_challenge.expires <= ? OR pending_recovery_challenge.scope != excluded.scope`
	args := []any{pendingRecoveryVerifier(verifier, c), c.Nonce, c.IssuedAt, c.ExpiresAt, id, c.Scope, c.ArchiveSHA256, now.Unix()}
	if forceReplace {
		whereClause = ""
		args = args[:len(args)-1]
	}
	result, err := s.db.ExecContext(ctx, `
	 INSERT INTO pending_recovery_challenge (singleton, stage_id, verifier, nonce, scope, digest, issued, expires)
	 SELECT 1, a.stage_id, ?, ?, a.retention_scope, a.ciphertext_sha256, ?, ?
	   FROM stage_archive a
	  WHERE a.stage_id = ? AND a.status = 'sealed' AND a.substatus != 'retired' AND a.retention_scope = ? AND a.ciphertext_sha256 = ?
	 ON CONFLICT(singleton) DO UPDATE SET
	  stage_id = excluded.stage_id, verifier = excluded.verifier, nonce = excluded.nonce, scope = excluded.scope,
	  digest = excluded.digest, issued = excluded.issued, expires = excluded.expires
	 `+whereClause, args...)
	return recoveryWriteResult(result, err)
}

// CancelRecoveryChallenge removes an unused pending recovery challenge (C-13).
func (s *Store) CancelRecoveryChallenge(ctx context.Context, id, scope string) error {
	if (id != "" && !ValidStageID(id)) || (scope != "" && !archiveDigestPattern.MatchString(scope)) {
		return ErrRecoveryChallengeChanged
	}
	_, err := s.db.ExecContext(ctx, `
	 DELETE FROM pending_recovery_challenge
	 WHERE singleton = 1 AND (? = '' OR stage_id = ?) AND (? = '' OR scope = ?)
	`, id, id, scope, scope)
	return err
}

// PendingRecoveryChallenge returns the exact active challenge for this
// enrollment and sealed backup without extending its lifetime.
func (s *Store) PendingRecoveryChallenge(ctx context.Context, id, verifier string, selection rescueproof.Challenge, now time.Time) (rescueproof.Challenge, error) {
	var c rescueproof.Challenge
	err := s.db.QueryRowContext(ctx, `
	 SELECT p.nonce, p.scope, p.digest, p.issued, p.expires FROM pending_recovery_challenge p
	  JOIN stage_archive a ON a.stage_id = p.stage_id
	  WHERE p.singleton = 1 AND p.stage_id = ? AND p.verifier = ? AND p.scope = ? AND p.digest = ?
	    AND p.issued <= ? AND p.expires > ?
	    AND a.status = 'sealed' AND a.retention_scope = p.scope AND a.ciphertext_sha256 = p.digest
	`, id, pendingRecoveryVerifier(verifier, selection), selection.Scope, selection.ArchiveSHA256, now.Unix(), now.Unix()).
		Scan(&c.Nonce, &c.Scope, &c.ArchiveSHA256, &c.IssuedAt, &c.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrRecoveryChallengeChanged
	}
	if err != nil {
		return c, fmt.Errorf("read active recovery challenge: %w", err)
	}
	c.Profile = selection.Profile
	c.StageJobID, c.StageReviewSHA256 = selection.StageJobID, selection.StageReviewSHA256
	if !c.ValidAt(now) {
		return rescueproof.Challenge{}, ErrRecoveryChallengeChanged
	}
	return c, nil
}

// RecordRecoveryReceipt atomically consumes the exact pending challenge.
// The caller must verify the signature and the stored archive before calling.
func (s *Store) RecordRecoveryReceipt(ctx context.Context, id, verifier string, r rescueproof.Receipt, now time.Time) (resultErr error) {
	c := r.Challenge
	if !ValidStageID(id) || !archiveDigestPattern.MatchString(verifier) || !c.ValidAt(now) ||
		r.Profile != c.RequiredProfile() || r.CompletedAt < c.IssuedAt || r.CompletedAt > now.Unix() || len(r.Signature) != 128 {
		return ErrRecoveryChallengeChanged
	}
	data, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("encode recovery receipt: %w", err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin recovery receipt write: %w", err)
	}
	defer func() {
		if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			resultErr = errors.Join(resultErr, fmt.Errorf("roll back recovery receipt write: %w", err))
		}
	}()
	result, err := tx.ExecContext(ctx, `
	 DELETE FROM pending_recovery_challenge
	  WHERE stage_id = ? AND verifier = ? AND nonce = ? AND scope = ? AND digest = ? AND issued = ? AND expires = ?
	    AND EXISTS (SELECT 1 FROM stage_archive a WHERE a.stage_id = pending_recovery_challenge.stage_id
	      AND a.status = 'sealed' AND a.retention_scope = pending_recovery_challenge.scope
	      AND a.ciphertext_sha256 = pending_recovery_challenge.digest)
	`, id, pendingRecoveryVerifier(verifier, c), c.Nonce, c.Scope, c.ArchiveSHA256, c.IssuedAt, c.ExpiresAt)
	if err := recoveryWriteResult(result, err); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
	 INSERT INTO latest_recovery_receipt (singleton, stage_id, verifier, receipt) VALUES (1, ?, ?, ?)
	 ON CONFLICT(singleton) DO UPDATE SET stage_id = excluded.stage_id, verifier = excluded.verifier, receipt = excluded.receipt
	`, id, verifier, string(data)); err != nil {
		return fmt.Errorf("record recovery receipt: %w", err)
	}
	if err := s.writeAuditSubjectAt(ctx, tx, "recovery_receipt_recorded", "", now); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit recovery receipt: %w", err)
	}
	return nil
}

// Keep legacy pending challenges usable while binding new pending rows to
// the exact required profile without changing the stored verifier for receipts.
func pendingRecoveryVerifier(verifier string, c rescueproof.Challenge) string {
	if c.StageBound() {
		sum := sha256.Sum256([]byte("pabu:pending-recovery-stage:v2\x00" + verifier + "\x00" + c.Profile + "\x00" + c.StageJobID + "\x00" + c.StageReviewSHA256))
		return hex.EncodeToString(sum[:])
	}
	if c.Profile == "" {
		return verifier
	}
	sum := sha256.Sum256([]byte("pabu:pending-recovery-profile:v1\x00" + verifier + "\x00" + c.Profile))
	return hex.EncodeToString(sum[:])
}

func recoveryWriteResult(result sql.Result, err error) error {
	if err != nil {
		return fmt.Errorf("write recovery challenge: %w", err)
	}
	num, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("check recovery challenge write: %w", err)
	}
	if num != 1 {
		return ErrRecoveryChallengeChanged
	}
	return nil
}

// LatestRecoveryReceipt returns only evidence still bound to the current
// enrollment and verifier, and to a matching sealed archive.
func (s *Store) LatestRecoveryReceipt(ctx context.Context, scope, verifier string) (string, rescueproof.Receipt, error) {
	return readLatestRecoveryReceipt(ctx, s.db, scope, verifier)
}

func readLatestRecoveryReceipt(ctx context.Context, q archiveQueryer, scope, verifier string) (string, rescueproof.Receipt, error) {
	var id, raw string
	var r rescueproof.Receipt
	err := q.QueryRowContext(ctx, `
	 SELECT a.stage_id, proof.receipt FROM latest_recovery_receipt proof
	 JOIN stage_archive a ON a.stage_id = proof.stage_id
	 WHERE proof.singleton = 1 AND proof.verifier = ? AND a.status = 'sealed' AND a.retention_scope = ?
	   AND a.ciphertext_sha256 = json_extract(proof.receipt, '$.challenge.archiveSha256')
	`, verifier, scope).Scan(&id, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", r, nil
	}
	if err != nil {
		return "", r, fmt.Errorf("read recovery evidence: %w", err)
	}
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		return "", r, fmt.Errorf("decode stored recovery evidence: %w", err)
	}
	return id, r, nil
}
