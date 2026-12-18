package controller

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/rescueproof"
	"github.com/hhftechnology/pangolin-backup-update/internal/rescuestage"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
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
	// browser connection. Extend write deadline on ALL rescue actions including
	// status so the server's WriteTimeout never truncates a slow worker reply (H-2).
	ctx, cancel := context.WithTimeout(r.Context(), 67*time.Second)
	defer cancel()
	deadline := http.NewResponseController(w)
	if err := deadline.SetWriteDeadline(time.Now().Add(68 * time.Second)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		problem(w, http.StatusServiceUnavailable, "Could not start the staging request")
		return
	}
	reply, err := rescuestage.Call(ctx, e.config.RescueMailbox, request)
	var held rescuestage.HeldError
	if errors.As(err, &held) {
		e.persistRescueOutcome(r.Context(), request.BackupID, request.CiphertextSHA256, request.JobID, rescuestage.Outcome{
			Review: rescuestage.Review{JobID: request.JobID}, State: "held", Reason: held.Reason,
		})
		problemWithReason(w, http.StatusConflict, "The worker could not confirm this request. Check its status before retrying an approval.", held.Reason)
		return
	}
	if errors.Is(err, rescuestage.ErrHeld) {
		problem(w, http.StatusConflict, "The worker could not confirm this request. Check its status before retrying an approval.")
		return
	}
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "The staging worker did not confirm the request. Check its status before retrying an approval.")
		return
	}
	if reply.Review != nil {
		e.persistRescueReview(r.Context(), request.BackupID, request.CiphertextSHA256, *reply.Review)
		respondJSON(w, http.StatusOK, reply.Review)
		return
	}
	if reply.Outcome != nil {
		e.persistRescueOutcome(r.Context(), request.BackupID, request.CiphertextSHA256, request.JobID, *reply.Outcome)
		if request.Action == rescuestage.Approve {
			if ext := e.extDB(); ext != nil {
				auditCtx, done := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Second)
				_ = ext.RecordAudit(auditCtx, "rescue_stage_approved", "", time.Now())
				done()
			}
		}
	}
	respondJSON(w, http.StatusOK, reply.Outcome)
}

func problemWithReason(w http.ResponseWriter, status int, message, reason string) {
	if reason == "" {
		problem(w, status, message)
		return
	}
	respondJSON(w, status, struct {
		Error  string `json:"error"`
		Reason string `json:"reason"`
	}{Error: message, Reason: reason})
}

func (e *stagedArchiveEndpoints) rescueJobStatus(w http.ResponseWriter, r *http.Request) {
	if e.config.RescueMailbox == "" {
		problem(w, http.StatusNotFound, "A local rescue staging worker is not enrolled")
		return
	}
	ext := e.extDB()
	if ext == nil {
		problem(w, http.StatusNotFound, "Server-side rescue job tracking is not available")
		return
	}
	id := r.PathValue("id")
	if !state.ValidStageID(id) {
		problem(w, http.StatusBadRequest, "Select a valid backup stage ID")
		return
	}
	job, err := ext.ReadRescueJob(r.Context(), id)
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not read saved rescue job state")
		return
	}
	if job == nil {
		respondJSON(w, http.StatusOK, struct {
			Job *state.RescueJobRecord `json:"job"`
		}{Job: nil})
		return
	}
	respondJSON(w, http.StatusOK, struct {
		Job *state.RescueJobRecord `json:"job"`
	}{Job: job})
}

func (e *stagedArchiveEndpoints) abandonRescueJob(w http.ResponseWriter, r *http.Request) {
	if e.config.RescueMailbox == "" {
		problem(w, http.StatusNotFound, "A local rescue staging worker is not enrolled")
		return
	}
	if !e.settings.acceptsMutation(r) {
		problem(w, http.StatusForbidden, "Use the configured controller origin")
		return
	}
	if !noRequestBody(w, r) {
		return
	}
	ext := e.extDB()
	if ext == nil {
		problem(w, http.StatusNotFound, "Server-side rescue job tracking is not available")
		return
	}
	id := r.PathValue("id")
	if !state.ValidStageID(id) {
		problem(w, http.StatusBadRequest, "Select a valid backup stage ID")
		return
	}
	if err := ext.DeleteRescueJob(r.Context(), id); err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not abandon saved rescue job")
		return
	}
	respondJSON(w, http.StatusOK, struct {
		Abandoned bool `json:"abandoned"`
	}{Abandoned: true})
}

func (e *stagedArchiveEndpoints) persistRescueReview(ctx context.Context, backupID, digest string, rev rescuestage.Review) {
	ext := e.extDB()
	if ext == nil {
		return
	}
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	_ = ext.SaveRescueJob(saveCtx, state.RescueJobRecord{
		BackupID:         backupID,
		CiphertextSHA256: digest,
		JobID:            rev.JobID,
		DestinationID:    rev.DestinationID,
		State:            "reviewed",
		ReviewSHA256:     rev.ReviewSHA256,
		UpdatedAt:        time.Now().UTC().Format(time.RFC3339Nano),
	})
}

func (e *stagedArchiveEndpoints) persistRescueOutcome(ctx context.Context, backupID, digest, jobID string, out rescuestage.Outcome) {
	ext := e.extDB()
	if ext == nil {
		return
	}
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	existing, _ := ext.ReadRescueJob(saveCtx, backupID)
	rec := state.RescueJobRecord{
		BackupID:         backupID,
		CiphertextSHA256: digest,
		JobID:            jobID,
		State:            out.State,
		Reason:           out.Reason,
		UpdatedAt:        time.Now().UTC().Format(time.RFC3339Nano),
	}
	if existing != nil && existing.JobID == jobID {
		rec.DestinationID = existing.DestinationID
		rec.ReviewSHA256 = existing.ReviewSHA256
	}
	if out.Review.JobID != "" {
		rec.JobID = out.Review.JobID
	}
	if out.Review.DestinationID != "" {
		rec.DestinationID = out.Review.DestinationID
	}
	if out.Review.ReviewSHA256 != "" {
		rec.ReviewSHA256 = out.Review.ReviewSHA256
	}
	_ = ext.SaveRescueJob(saveCtx, rec)
}

func (e *stagedArchiveEndpoints) rescueWorkerProfile() string {
	if e.config.RecoveryProfile == rescueproof.ProfileWithoutCrowdSec {
		return "without-crowdsec"
	}
	return "with-crowdsec"
}

func (e *stagedArchiveEndpoints) rescueStageEligible(ctx context.Context, backupID, digest string) (bool, error) {
	entry, err := e.lookupArchiveEntry(ctx, backupID)
	if err != nil {
		return false, err
	}
	if entry == nil || entry.CiphertextSHA256 != digest {
		return false, nil
	}
	rows := []archiveHistoryEntry{{StageArchiveEntry: *entry}}
	if err := e.markQuarantined(rows); err != nil {
		return false, err
	}
	return e.enrolledSealedEntry(rows[0]), nil
}
