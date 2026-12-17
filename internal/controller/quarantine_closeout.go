package controller

import (
	"context"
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
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	var review quarantineCloseout
	err := e.verifier.db.WithRetentionSnapshot(ctx, e.scope, e.verifier.fingerprint, func(snapshot state.RetentionSnapshot) error {
		var err error
		review, err = e.quarantineCloseoutFrom(ctx, id, input.Digest, time.Now(), snapshot)
		return err
	})
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not verify the quarantine review")
		return
	}
	respondJSON(w, http.StatusOK, review)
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
	rows := previewRetention(snapshot.History, e.scope, e.keep)
	if err := e.attachRecoveryEvidence(rows, snapshot.ReceiptID, snapshot.Receipt, now); err != nil {
		return result, err
	}
	if err := e.markQuarantined(rows); err != nil {
		return result, err
	}
	index := slices.IndexFunc(rows, func(row archiveHistoryEntry) bool {
		return row.ID == id && row.RetentionScope == e.scope && row.Status == "sealed" &&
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
	status, err := checkVaultCopy(ctx, dir, id+".age", digest)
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
		if row.Quarantined || row.RetentionScope != e.scope || row.Status != "sealed" ||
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
	if len(keepers) < e.keep {
		return hold("keeper-copy-unverified")
	}
	if !slices.Contains(keepers, anchor) {
		keepers = append(keepers, anchor)
	}
	for _, keeper := range keepers {
		if status, err := checkVaultCopy(ctx, e.config.VaultDirectory, keeper.ID+".age", keeper.Digest); err != nil || status != "matches" {
			return hold("keeper-copy-unverified")
		}
	}
	result.Status, result.KeeperID = "reviewed", anchor.ID
	return result, nil
}
