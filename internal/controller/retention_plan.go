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
	Status        string               `json:"status"`
	Reason        string               `json:"reason,omitempty"`
	AnchorID      string               `json:"anchorStageId,omitempty"`
	Keep          int                  `json:"keep"`
	Candidate     *retentionPlanTarget `json:"candidate,omitempty"`
	Fingerprint   string               `json:"planSHA256,omitempty"`
	MissingCopies []string             `json:"missingCopies,omitempty"`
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
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	result, err := e.buildRetentionPlan(ctx, time.Now())
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not confirm the retention review")
		return
	}
	respondJSON(w, http.StatusOK, result)
}

// verifyKeepersAndAnchor unifies keeper and rehearsal anchor ciphertext
// verification on disk across retention review and quarantine closeout (B-17).
func (e *stagedArchiveEndpoints) verifyKeepersAndAnchor(ctx context.Context, keepers []retentionPlanTarget, anchor retentionPlanTarget) bool {
	targets := keepers
	if anchor.ID != "" && !slices.Contains(targets, anchor) {
		targets = append(slices.Clone(keepers), anchor)
	}
	maxBytes := e.maxCiphertextBytes()
	for _, target := range targets {
		if status, err := checkVaultCopyWithLimit(ctx, e.config.VaultDirectory, target.ID+".age", target.Digest, maxBytes); err != nil || status != "matches" {
			return false
		}
	}
	return true
}

// buildRetentionPlan reads the ledger snapshot in a short read transaction and
// verifies multi-megabyte vault files outside SQLite so no database write lock
// is held during filesystem hashing (M-2, H-1).
func (e *stagedArchiveEndpoints) buildRetentionPlan(ctx context.Context, now time.Time) (retentionPlanResult, error) {
	if ext, ok := e.verifier.db.(recoveryReceiptExtendedStore); ok {
		snapshot, err := ext.ReadRetentionSnapshot(ctx, e.scope, e.verifier.fingerprint)
		if err != nil {
			return retentionPlanResult{}, err
		}
		return e.retentionPlanFrom(ctx, now, snapshot)
	}
	var result retentionPlanResult
	err := e.verifier.db.WithRetentionSnapshot(ctx, e.scope, e.verifier.fingerprint, func(snapshot state.RetentionSnapshot) error {
		var err error
		result, err = e.retentionPlanFrom(ctx, now, snapshot)
		return err
	})
	return result, err
}

type eligibleRetentionCandidate struct {
	target   retentionPlanTarget
	finished time.Time
	row      int
}

func (e *stagedArchiveEndpoints) retentionPlanFrom(ctx context.Context, now time.Time, snapshot state.RetentionSnapshot) (retentionPlanResult, error) {
	result := retentionPlanResult{Status: "held", Keep: e.keep}
	entries := previewRetention(snapshot.History, e.scope, e.keep, e.retiredScopes...)
	if err := e.attachRecoveryEvidence(entries, snapshot.ReceiptID, snapshot.Receipt, now); err != nil {
		return result, fmt.Errorf("read retention proof: %w", err)
	}
	if err := e.markQuarantined(entries); err != nil {
		return result, err
	}
	var keepers []retentionPlanTarget
	var anchor *time.Time
	var anchorTarget retentionPlanTarget
	var candidates []eligibleRetentionCandidate
	anchorRow := -1
	for index, entry := range entries {
		if entry.Quarantined || entry.Substatus == "retired" || entry.RetentionScope != e.scope ||
			entry.Status != "sealed" || entry.CiphertextSHA256 == "" || entry.FinishedAt == nil {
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
			candidates = append(candidates, eligibleRetentionCandidate{target: target, finished: *entry.FinishedAt, row: index})
		}
	}
	if len(candidates) == 0 {
		result.Status = "nothing-to-review"
		return result, nil
	}
	oldest := candidates[len(candidates)-1]
	if anchor == nil || anchorRow >= oldest.row || oldest.finished.Unix() > anchor.Unix() {
		result.Reason = "fresh-keeper-rehearsal-required"
		return result, nil
	}
	// A scheduled run may make a newer backup than the latest known-good
	// archive. Preserve and recheck that extra keeper, rather than requiring
	// a rehearsal of the just-created file before considering older copies.
	if !slices.Contains(keepers, anchorTarget) {
		keepers = append(keepers, anchorTarget)
	}
	if !e.verifyKeepersAndAnchor(ctx, keepers, anchorTarget) {
		result.Reason = "keeper-copy-not-confirmed"
		return result, nil
	}
	// Walk eligible candidates oldest-to-newest so one missing file on disk
	// is reported in missingCopies and skipped rather than wedging retention
	// indefinitely; a tampered/unreadable file still halts immediately (M-7).
	maxBytes := e.maxCiphertextBytes()
	var chosen *retentionPlanTarget
	sawFreshnessBlock := false
	for i := len(candidates) - 1; i >= 0; i-- {
		cand := candidates[i]
		if anchorRow >= cand.row || cand.finished.Unix() > anchor.Unix() {
			sawFreshnessBlock = true
			continue
		}
		status, err := checkVaultCopyWithLimit(ctx, e.config.VaultDirectory, cand.target.ID+".age", cand.target.Digest, maxBytes)
		if err == nil && status == "matches" {
			target := cand.target
			chosen = &target
			break
		}
		if err == nil && status == "missing" {
			result.MissingCopies = append(result.MissingCopies, cand.target.ID)
			continue
		}
		result.Reason = "candidate-copy-not-confirmed"
		return result, nil
	}
	if chosen == nil {
		if len(result.MissingCopies) > 0 {
			result.Reason = "candidate-copy-not-confirmed"
		} else if sawFreshnessBlock {
			result.Reason = "fresh-keeper-rehearsal-required"
		} else {
			result.Reason = "candidate-copy-not-confirmed"
		}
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
	}{e.scope, e.verifier.fingerprint, result.AnchorID, anchor.Unix(), keepers, *chosen})
	if err != nil {
		return result, fmt.Errorf("encode retention review: %w", err)
	}
	sum := sha256.Sum256(append([]byte("pabu:retention-plan:v1\x00"), payload...))
	result.Status, result.Candidate, result.Fingerprint = "reviewable", chosen, hex.EncodeToString(sum[:])
	return result, nil
}
