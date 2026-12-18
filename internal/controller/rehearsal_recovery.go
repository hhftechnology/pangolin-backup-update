package controller

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/rescueproof"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

type rehearsalRecoveryStore interface {
	BindRehearsalRecovery(context.Context, int64, string, string, string, rescueproof.Receipt, time.Time) error
}

type rehearsalRecoverySelection struct {
	Revision    int64  `json:"revision"`
	BackupID    string `json:"backupId"`
	Digest      string `json:"ciphertextSha256"`
	JobID       string `json:"stageJobId"`
	Review      string `json:"stageReviewSha256"`
	CompletedAt int64  `json:"completedAt"`
}

func (e *inventoryEndpoints) bindRehearsalRecovery(w http.ResponseWriter, r *http.Request) {
	if !e.requireOrigin(w, r) {
		return
	}
	archive := e.archive
	store, enabled := e.db.(rehearsalRecoveryStore)
	if archive == nil || archive.verifier == nil || !enabled {
		problem(w, http.StatusNotFound, "Signed recovery verification is not enrolled")
		return
	}
	var body rehearsalRecoverySelection
	if !decodeInventory(w, r, &body) {
		return
	}
	if !validID(body.Revision) || !state.ValidStageID(body.BackupID) || !state.ValidStageID(body.JobID) ||
		!isRetentionDigest(body.Digest) || !isRetentionDigest(body.Review) || body.CompletedAt <= 0 {
		problem(w, http.StatusBadRequest, "Choose the exact signed recovery job and draft revision")
		return
	}
	if e.currentRehearsal(w, r, body.Revision) == nil {
		return
	}
	select {
	case archive.slot <- struct{}{}:
		defer func() { <-archive.slot }()
	default:
		problem(w, http.StatusConflict, "A backup or vault operation is already running")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	id, receipt, err := archive.verifier.db.LatestRecoveryReceipt(ctx, archive.scope, archive.verifier.fingerprint)
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not read signed recovery evidence")
		return
	}
	challenge := receipt.Challenge
	if body.BackupID != id || body.Digest != challenge.ArchiveSHA256 || body.JobID != challenge.StageJobID ||
		body.Review != challenge.StageReviewSHA256 || body.CompletedAt != receipt.CompletedAt || challenge.Scope != archive.scope ||
		challenge.Profile != archive.config.RecoveryProfile || !state.RecentRehearsalRecovery(time.Now(), receipt) ||
		!rescueproof.Verify(receipt, challenge, archive.verifier.key, time.Unix(receipt.CompletedAt, 0)) {
		problem(w, http.StatusConflict, "The selected verification is no longer current. Check this recovery job again")
		return
	}
	status, err := checkVaultCopy(ctx, archive.config.VaultDirectory, id+".age", body.Digest)
	if err != nil || status != "matches" {
		problem(w, http.StatusConflict, "The original encrypted vault copy could not be confirmed")
		return
	}
	switch err := store.BindRehearsalRecovery(ctx, body.Revision, archive.scope, archive.verifier.fingerprint, id, receipt, time.Now()); {
	case errors.Is(err, state.ErrRehearsalRevision):
		problem(w, http.StatusConflict, "The draft already has a different reference or changed. Review and save a new revision")
	case errors.Is(err, state.ErrRecoveryChallengeChanged):
		problem(w, http.StatusConflict, "The recovery evidence changed before it could be attached")
	case err != nil:
		problem(w, http.StatusServiceUnavailable, "Could not attach the isolated recovery reference")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
