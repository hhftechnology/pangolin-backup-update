package controller

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/rescueproof"
	"github.com/hhftechnology/pangolin-backup-update/internal/rescuestage"
)

func (e *stagedArchiveEndpoints) rescueStageRequest(w http.ResponseWriter, r *http.Request) {
	if e.config.RescueMailbox == "" {
		problem(w, http.StatusNotFound, "A local rescue staging worker is not enrolled")
		return
	}
	if !e.settings.acceptsMutation(r) {
		problem(w, http.StatusForbidden, "Use the configured controller origin")
		return
	}
	var input struct {
		Action           string `json:"action"`
		JobID            string `json:"jobId"`
		CiphertextSHA256 string `json:"ciphertextSHA256"`
		ReviewSHA256     string `json:"reviewSha256,omitempty"`
	}
	if !decodeInventory(w, r, &input) {
		return
	}
	request := rescuestage.Request{Action: input.Action, JobID: input.JobID, BackupID: r.PathValue("id"),
		CiphertextSHA256: input.CiphertextSHA256, Profile: e.rescueWorkerProfile(), ReviewSHA256: input.ReviewSHA256}
	if !request.Valid() {
		problem(w, http.StatusBadRequest, "Select the exact backup and reviewed rescue job")
		return
	}
	eligible, err := e.rescueStageEligible(r.Context(), request.BackupID, request.CiphertextSHA256)
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not verify the current backup enrollment")
		return
	}
	if !eligible {
		problem(w, http.StatusConflict, "Select a sealed matching backup in the current active vault enrollment")
		return
	}
	// The local worker keeps an admitted operation independent from a dropped
	// browser connection. Status can be rechecked; approval cannot be replayed.
	ctx, cancel := context.WithTimeout(r.Context(), 67*time.Second)
	defer cancel()
	if request.Action != rescuestage.Status {
		deadline := http.NewResponseController(w)
		if err := deadline.SetWriteDeadline(time.Now().Add(68 * time.Second)); err != nil && !errors.Is(err, http.ErrNotSupported) {
			problem(w, http.StatusServiceUnavailable, "Could not start the staging request")
			return
		}
	}
	reply, err := rescuestage.Call(ctx, e.config.RescueMailbox, request)
	if errors.Is(err, rescuestage.ErrHeld) {
		problem(w, http.StatusConflict, "The worker could not confirm this request. Check its status before retrying an approval.")
		return
	}
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "The staging worker did not confirm the request. Check its status before retrying an approval.")
		return
	}
	if reply.Review != nil {
		respondJSON(w, http.StatusOK, reply.Review)
		return
	}
	respondJSON(w, http.StatusOK, reply.Outcome)
}

func (e *stagedArchiveEndpoints) rescueWorkerProfile() string {
	if e.config.RecoveryProfile == rescueproof.ProfileWithoutCrowdSec {
		return "without-crowdsec"
	}
	return "with-crowdsec"
}

func (e *stagedArchiveEndpoints) rescueStageEligible(ctx context.Context, backupID, digest string) (bool, error) {
	history, err := e.db.StageArchiveHistory(ctx)
	if err != nil {
		return false, err
	}
	chosen := previewRetention(history, e.scope, e.keep)
	if err := e.markQuarantined(chosen); err != nil {
		return false, err
	}
	for _, entry := range chosen {
		if entry.ID == backupID && entry.CiphertextSHA256 == digest && e.enrolledSealedEntry(entry) {
			return true, nil
		}
	}
	return false, nil
}
