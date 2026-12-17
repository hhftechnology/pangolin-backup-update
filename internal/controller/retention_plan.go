package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

const maxRetentionProofAge = 7 * 24 * time.Hour

type retentionPlanTarget struct {
	ID     string `json:"stageId"`
	Digest string `json:"ciphertextSHA256"`
}

type retentionPlanResult struct {
	Status      string               `json:"status"`
	Reason      string               `json:"reason,omitempty"`
	AnchorID    string               `json:"anchorStageId,omitempty"`
	Keep        int                  `json:"keep"`
	Candidate   *retentionPlanTarget `json:"candidate,omitempty"`
	Fingerprint string               `json:"planSHA256,omitempty"`
}

func (e *stagedArchiveEndpoints) retentionPlan(w http.ResponseWriter, r *http.Request) {
	if e.verifier == nil || e.scope == "" {
		problem(w, http.StatusNotFound, "A scoped vault and recovery verifier are required")
		return
	}
	if !e.settings.acceptsMutation(r) {
		problem(w, http.StatusForbidden, "Review retention from the configured controller origin")
		return
	}
	if !noRequestBody(w, r) {
		return
	}
	select {
	case e.slot <- struct{}{}:
		defer func() { <-e.slot }()
	default:
		problem(w, http.StatusConflict, "A backup or vault check is already running")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	result, err := e.buildRetentionPlan(ctx, time.Now())
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not confirm the retention review")
		return
	}
	respondJSON(w, http.StatusOK, result)
}

// A preview is not authorization. Only the recent bounded ledger is in view,
// all keeper ciphertexts must still match, and a trusted fresh rehearsal must
// protect the newest verified anchor as well. Review at most one old file per request.
func (e *stagedArchiveEndpoints) buildRetentionPlan(ctx context.Context, now time.Time) (retentionPlanResult, error) {
	var result retentionPlanResult
	err := e.verifier.db.WithRetentionSnapshot(ctx, e.scope, e.verifier.fingerprint, func(snapshot state.RetentionSnapshot) error {
		var err error
		result, err = e.retentionPlanFrom(ctx, now, snapshot)
		return err
	})
	return result, err
}

func (e *stagedArchiveEndpoints) retentionPlanFrom(ctx context.Context, now time.Time, snapshot state.RetentionSnapshot) (retentionPlanResult, error) {
	result := retentionPlanResult{Status: "held", Keep: e.keep}
	entries := previewRetention(snapshot.History, e.scope, e.keep)
	if err := e.attachRecoveryEvidence(entries, snapshot.ReceiptID, snapshot.Receipt, now); err != nil {
		return result, fmt.Errorf("read retention proof: %w", err)
	}
	if err := e.markQuarantined(entries); err != nil {
		return result, err
	}
	var keepers []retentionPlanTarget
	var anchor *time.Time
	var anchorTarget retentionPlanTarget
	var candidate *retentionPlanTarget
	var candidateFinished time.Time
	anchorRow, candidateRow := -1, -1
	for index, entry := range entries {
		if entry.Quarantined || entry.RetentionScope != e.scope || entry.Status != "sealed" || entry.CiphertextSHA256 == "" || entry.FinishedAt == nil {
			continue
		}
		target := retentionPlanTarget{ID: entry.ID, Digest: entry.CiphertextSHA256}
		if entry.RecoveryVerifiedAt != nil && !entry.RecoveryVerifiedAt.After(now) &&
			now.Sub(*entry.RecoveryVerifiedAt) <= maxRetentionProofAge && entry.RecoveryVerifiedAt.Unix() >= entry.FinishedAt.Unix() {
			anchor, anchorTarget, result.AnchorID, anchorRow = entry.RecoveryVerifiedAt, target, entry.ID, index
		}
		if len(keepers) < e.keep {
			keepers = append(keepers, target)
		} else if !entry.Protected && entry.RecoveryVerifiedAt == nil &&
			(entry.ID != snapshot.PendingID || snapshot.PendingUntil <= now.Unix()) {
			candidate, candidateFinished, candidateRow = &target, *entry.FinishedAt, index
		}
	}
	switch {
	case candidate == nil:
		result.Status = "nothing-to-review"
		return result, nil
	case anchor == nil || anchorRow >= candidateRow || candidateFinished.Unix() > anchor.Unix():
		result.Reason = "fresh-keeper-rehearsal-required"
		return result, nil
	}
	// A scheduled run may make a newer backup than the latest known-good
	// archive. Preserve and recheck that extra keeper, rather than requiring
	// a rehearsal of the just-created file before considering older copies.
	if !slices.Contains(keepers, anchorTarget) {
		keepers = append(keepers, anchorTarget)
	}
	for _, target := range keepers {
		if status, err := checkVaultCopy(ctx, e.config.VaultDirectory, target.ID+".age", target.Digest); err != nil || status != "matches" {
			result.Reason = "keeper-copy-not-confirmed"
			return result, nil
		}
	}
	if status, err := checkVaultCopy(ctx, e.config.VaultDirectory, candidate.ID+".age", candidate.Digest); err != nil || status != "matches" {
		result.Reason = "candidate-copy-not-confirmed"
		return result, nil
	}
	// The opaque digest is useful as a compare-and-swap input later. It
	// commits to the current key, scope, keeper identities and candidate, but
	// carries no authority or retained proof of on-disk state.
	payload, err := json.Marshal(struct {
		Scope, Verifier, Anchor string
		Completed               int64
		Keepers                 []retentionPlanTarget
		Candidate               retentionPlanTarget
	}{e.scope, e.verifier.fingerprint, result.AnchorID, anchor.Unix(), keepers, *candidate})
	if err != nil {
		return result, fmt.Errorf("encode retention review: %w", err)
	}
	sum := sha256.Sum256(append([]byte("pabu:retention-plan:v1\x00"), payload...))
	result.Status, result.Candidate, result.Fingerprint = "reviewable", candidate, hex.EncodeToString(sum[:])
	return result, nil
}
