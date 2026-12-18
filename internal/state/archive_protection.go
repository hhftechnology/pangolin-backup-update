package state

import (
	"context"
	"errors"
	"fmt"
	"time"
)

const archiveProtectionSchema = `
 CREATE TABLE stage_archive_protection (
  stage_id TEXT PRIMARY KEY REFERENCES stage_archive(stage_id) ON DELETE RESTRICT,
  ciphertext_sha256 TEXT NOT NULL CHECK(length(ciphertext_sha256) = 64 AND ciphertext_sha256 NOT GLOB '*[^0-9a-f]*')
 ) STRICT;
`

var ErrArchiveProtectionConflict = errors.New("archive identity or protection changed")

// SetStageArchiveProtection changes only controller metadata. The ID and
// ciphertext digest must still match a sealed entry, never a vault path.
func (s *Store) SetStageArchiveProtection(ctx context.Context, id, digest string, protect bool) (resultErr error) {
	if !ValidStageID(id) || !archiveDigestPattern.MatchString(digest) {
		return ErrArchiveProtectionConflict
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin archive protection write: %w", err)
	}
	defer finishTx(tx, &resultErr)
	query := `DELETE FROM stage_archive_protection
		WHERE stage_id = ? AND ciphertext_sha256 = ? AND EXISTS(
		 SELECT 1 FROM stage_archive AS a WHERE a.stage_id = stage_archive_protection.stage_id
		  AND a.ciphertext_sha256 = stage_archive_protection.ciphertext_sha256 AND a.status = 'sealed' AND a.substatus != 'retired'
		)`
	if protect {
		query = `INSERT INTO stage_archive_protection (stage_id, ciphertext_sha256)
			SELECT stage_id, ciphertext_sha256 FROM stage_archive
			WHERE stage_id = ? AND ciphertext_sha256 = ? AND status = 'sealed' AND substatus != 'retired'
			ON CONFLICT(stage_id) DO NOTHING`
	}
	result, err := tx.ExecContext(ctx, query, id, digest)
	if err != nil {
		return fmt.Errorf("write archive protection: %w", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("verify archive protection write: %w", err)
	}
	if count != 1 {
		return ErrArchiveProtectionConflict
	}
	subject := "unprotected"
	if protect {
		subject = "protected"
	}
	if err := s.writeAuditSubjectAt(ctx, tx, "archive_protection_changed", subject, time.Now()); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit archive protection write: %w", err)
	}
	return nil
}
