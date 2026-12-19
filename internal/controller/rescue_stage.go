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
	job, err := e.readRescueJob(r.Context(), ext, id)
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
	entry, err := e.lookupArchiveEntry(r.Context(), id)
	if err == nil && entry != nil {
		err = ext.DeleteRescueJob(r.Context(), id, entry.CiphertextSHA256, "")
	}
	if err != nil {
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
	profile := rev.Profile
	if profile == "" {
		profile = e.rescueWorkerProfile()
	}
	// A reviewed, not yet approved job is stored unsubmitted with no state.
	_ = ext.SaveRescueJob(saveCtx, state.RescueJobRecord{
		BackupID:         backupID,
		CiphertextSHA256: digest,
		JobID:            rev.JobID,
		DestinationID:    rev.DestinationID,
		Profile:          profile,
		ReviewSHA256:     rev.ReviewSHA256,
	}, time.Now())
}

// readRescueJob returns the saved job for the archive's current fingerprint,
// with the state the UI expects: reviewed before approval, submitted while
// the result is unknown, then the worker's final state.
func (e *stagedArchiveEndpoints) readRescueJob(ctx context.Context, ext stageArchiveExtendedStore, backupID string) (*state.RescueJobRecord, error) {
	entry, err := e.lookupArchiveEntry(ctx, backupID)
	if err != nil || entry == nil {
		return nil, err
	}
	job, err := ext.ReadRescueJob(ctx, backupID, entry.CiphertextSHA256)
	if err != nil || job == nil {
		return job, err
	}
	if job.State == "" {
		job.State = "reviewed"
		if job.Submitted {
			job.State = "submitted"
		}
	}
	return job, nil
}

func (e *stagedArchiveEndpoints) persistRescueOutcome(ctx context.Context, backupID, digest, jobID string, out rescuestage.Outcome) {
	ext := e.extDB()
	if ext == nil {
		return
	}
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	existing, _ := ext.ReadRescueJob(saveCtx, backupID, digest)
	rec := state.RescueJobRecord{
		BackupID:         backupID,
		CiphertextSHA256: digest,
		JobID:            jobID,
		Profile:          e.rescueWorkerProfile(),
		Submitted:        true,
		State:            out.State,
		Reason:           out.Reason,
	}
	// The store keeps final worker states only. A held request stays
	// submitted with its reason until the worker confirms a result.
	if rec.State != "prepared" && rec.State != "failed" && rec.State != "unconfirmed" {
		rec.State = ""
	}
	if existing != nil && existing.JobID == jobID {
		rec.DestinationID = existing.DestinationID
		rec.ReviewSHA256 = existing.ReviewSHA256
		rec.Profile = existing.Profile
	}
	if out.Review.Profile != "" {
		rec.Profile = out.Review.Profile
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
	_ = ext.SaveRescueJob(saveCtx, rec, time.Now())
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
