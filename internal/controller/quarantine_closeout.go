package controller

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

const minimumQuarantineAge = 24 * time.Hour

type quarantineCloseout struct {
	Status    string     `json:"status"`
	Reason    string     `json:"reason,omitempty"`
	StageID   string     `json:"stageId"`
	Digest    string     `json:"ciphertextSHA256"`
	Bytes     int64      `json:"bytes,omitempty"`
	MovedAt   *time.Time `json:"movedAt,omitempty"`
	KeeperID  string     `json:"keeperStageId,omitempty"`
	CanDelete bool       `json:"canDelete"`
}

func (e *stagedArchiveEndpoints) reviewQuarantine(w http.ResponseWriter, r *http.Request) {
	if e.config.RetentionQuarantine != "1" || e.verifier == nil || e.scope == "" {
		problem(w, http.StatusNotFound, "Quarantine review is not enabled")
		return
	}
	if !e.settings.acceptsMutation(r) {
		problem(w, http.StatusForbidden, "Review quarantine from the configured controller origin")
		return
	}
	var input struct {
		Digest string `json:"ciphertextSHA256"`
	}
	if !decodeInventory(w, r, &input) {
		return
	}
	id := r.PathValue("id")
	if !state.ValidStageID(id) || !isRetentionDigest(input.Digest) {
		problem(w, http.StatusBadRequest, "Choose a quarantined backup and its recorded fingerprint")
		return
	}
	select {
	case e.slot <- struct{}{}:
		defer func() { <-e.slot }()
	default:
		problem(w, http.StatusConflict, "A backup or vault operation is already running")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	var review quarantineCloseout
	var err error
	if ext, ok := e.verifier.db.(recoveryReceiptExtendedStore); ok {
		var snapshot state.RetentionSnapshot
		snapshot, err = ext.ReadRetentionSnapshot(ctx, e.scope, e.verifier.fingerprint)
		if err == nil {
			review, err = e.quarantineCloseoutFrom(ctx, id, input.Digest, time.Now(), snapshot)
		}
	} else {
		err = e.verifier.db.WithRetentionSnapshot(ctx, e.scope, e.verifier.fingerprint, func(snapshot state.RetentionSnapshot) error {
			var innerErr error
			review, innerErr = e.quarantineCloseoutFrom(ctx, id, input.Digest, time.Now(), snapshot)
			return innerErr
		})
	}
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not verify the quarantine review")
		return
	}
	respondJSON(w, http.StatusOK, review)
}

// deleteQuarantine permanently deletes a quarantined backup only when
// PABU_ALLOW_QUARANTINE_DELETE=1, >=24h quarantine age has elapsed, all keepers
// and a fresh rehearsal anchor verify on disk, and the operator confirms the
// exact archive name and SHA-256 (§7.2).
func (e *stagedArchiveEndpoints) deleteQuarantine(w http.ResponseWriter, r *http.Request) {
	if e.config.RetentionQuarantine != "1" || e.config.AllowQuarantineDelete != "1" || e.verifier == nil || e.scope == "" {
		problem(w, http.StatusNotFound, "Audited quarantine deletion is not enabled")
		return
	}
	if !e.settings.acceptsMutation(r) {
		problem(w, http.StatusForbidden, "Delete quarantined backups from the configured controller origin")
		return
	}
	var input struct {
		CiphertextSHA256 string `json:"ciphertextSHA256"`
		ConfirmArchive   string `json:"confirmArchive"`
	}
	if !decodeInventory(w, r, &input) {
		return
	}
	id := r.PathValue("id")
	if !state.ValidStageID(id) || input.ConfirmArchive != id+".age" || !isRetentionDigest(input.CiphertextSHA256) {
		problem(w, http.StatusBadRequest, "Confirm the exact quarantined archive and its recorded fingerprint")
		return
	}
	select {
	case e.slot <- struct{}{}:
		defer func() { <-e.slot }()
	default:
		problem(w, http.StatusConflict, "A backup or vault operation is already running")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 16*time.Second)
	defer cancel()
	lockCtx, release := context.WithTimeout(context.WithoutCancel(ctx), 18*time.Second)
	defer release()
	err := e.runQuarantineRelocation(ctx, lockCtx, func(snapshot state.RetentionSnapshot) error {
		review, err := e.quarantineCloseoutFrom(ctx, id, input.CiphertextSHA256, time.Now(), snapshot)
		if err != nil {
			return err
		}
		if review.Status != "reviewed" || !review.CanDelete {
			return errQuarantineConflict
		}
		return nil
	}, func(state.RetentionSnapshot) (*state.QuarantineRelocation, error) {
		if err := deleteQuarantinedVaultArchive(ctx, e.config.VaultDirectory, id+".age", input.CiphertextSHA256, e.maxCiphertextBytes()); err != nil {
			return nil, err
		}
		return &state.QuarantineRelocation{ID: id, Digest: input.CiphertextSHA256, MovedAt: time.Now(), DeleteQuarantined: true}, nil
	})
	if errors.Is(err, errQuarantineConflict) || errors.Is(err, state.ErrRetentionStateChanged) {
		problem(w, http.StatusConflict, "The quarantined backup is not eligible for deletion. Review quarantine again.")
		return
	}
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not complete the quarantined archive deletion")
		return
	}
	e.respond(w, r.Context())
}

func (e *stagedArchiveEndpoints) quarantineCloseoutFrom(ctx context.Context, id, digest string, now time.Time, snapshot state.RetentionSnapshot) (quarantineCloseout, error) {
	result := quarantineCloseout{Status: "held", StageID: id, Digest: digest}
	hold := func(reason string) (quarantineCloseout, error) {
		result.Reason = reason
		return result, nil
	}
	if _, ok := canonicalArchiveDirectory(e.config.VaultDirectory, true); !ok {
		return hold("vault-unavailable")
	}
	rows := previewRetention(snapshot.History, e.scope, e.keep, e.retiredScopes...)
	if err := e.attachRecoveryEvidence(rows, snapshot.ReceiptID, snapshot.Receipt, now); err != nil {
		return result, err
	}
	if err := e.markQuarantined(rows); err != nil {
		return result, err
	}
	index := slices.IndexFunc(rows, func(row archiveHistoryEntry) bool {
		return row.ID == id && row.RetentionScope == e.scope && row.Status == "sealed" && row.Substatus != "retired" &&
			row.CiphertextSHA256 == digest && row.FinishedAt != nil && row.Quarantined
	})
	if index < 0 {
		return hold("not-in-quarantine")
	}
	candidate := rows[index]
	if candidate.Protected || candidate.RecoveryVerifiedAt != nil ||
		(candidate.ID == snapshot.PendingID && snapshot.PendingUntil > now.Unix()) {
		return hold("protected-or-in-use")
	}
	// The size is shown only after rehashing the exact quarantined copy and
	// confirming the original file identity. Do not read mtime as move time.
	dir := filepath.Join(e.config.VaultDirectory, quarantineDir)
	target := filepath.Join(dir, id+".age")
	before, err := os.Lstat(target)
	if err != nil || !before.Mode().IsRegular() || before.Mode().Perm()&0077 != 0 {
		return hold("quarantined-copy-unverified")
	}
	status, err := checkVaultCopyWithLimit(ctx, dir, id+".age", digest, e.maxCiphertextBytes())
	after, statErr := os.Lstat(target)
	if err != nil || status != "matches" || statErr != nil || !os.SameFile(before, after) ||
		before.Size() != after.Size() || before.Mode() != after.Mode() || !before.ModTime().Equal(after.ModTime()) {
		return hold("quarantined-copy-unverified")
	}
	result.Bytes = before.Size()
	moved := candidate.QuarantinedAt
	if moved == nil || moved.After(now) || moved.Unix() < candidate.FinishedAt.Unix() {
		return hold("relocation-unrecorded")
	}
	result.MovedAt = moved
	if now.Sub(*moved) < minimumQuarantineAge {
		return hold("quarantine-too-recent")
	}
	keepers := make([]retentionPlanTarget, 0, e.keep)
	var anchor retentionPlanTarget
	for i, row := range rows {
		if row.Quarantined || row.Substatus == "retired" || row.RetentionScope != e.scope || row.Status != "sealed" ||
			!isRetentionDigest(row.CiphertextSHA256) || row.FinishedAt == nil {
			continue
		}
		item := retentionPlanTarget{ID: row.ID, Digest: row.CiphertextSHA256}
		if len(keepers) < e.keep {
			keepers = append(keepers, item)
		}
		if proof := row.RecoveryVerifiedAt; i < index && proof != nil && !proof.After(now) &&
			now.Sub(*proof) <= maxRetentionProofAge && proof.Unix() >= row.FinishedAt.Unix() &&
			proof.Unix() >= candidate.FinishedAt.Unix() && row.CiphertextSHA256 != digest {
			anchor = item
		}
	}
	if anchor.ID == "" {
		return hold("fresh-keeper-required")
	}
	if len(keepers) < e.keep || !e.verifyKeepersAndAnchor(ctx, keepers, anchor) {
		return hold("keeper-copy-unverified")
	}
	result.Status, result.KeeperID = "reviewed", anchor.ID
	result.CanDelete = e.config.AllowQuarantineDelete == "1"
	return result, nil
}
