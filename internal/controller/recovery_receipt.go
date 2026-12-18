package controller

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/rescueproof"
	"github.com/hhftechnology/pangolin-backup-update/internal/rescuestage"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

type recoveryReceiptStore interface {
	WithRetentionSnapshot(context.Context, string, string, func(state.RetentionSnapshot) error) error
	WithQuarantineRelocation(context.Context, string, string, func(state.RetentionSnapshot) (*state.QuarantineRelocation, error)) error
	LatestRecoveryReceipt(context.Context, string, string) (string, rescueproof.Receipt, error)
	IssueRecoveryChallenge(context.Context, string, string, rescueproof.Challenge, time.Time) error
	PendingRecoveryChallenge(context.Context, string, string, rescueproof.Challenge, time.Time) (rescueproof.Challenge, error)
	RecordRecoveryReceipt(context.Context, string, string, rescueproof.Receipt, time.Time) error
}

// recoveryReceiptExtendedStore captures the v17 unlocked snapshot & CAS
// relocation + challenge replacement/cancellation methods (M-2, C-13).
type recoveryReceiptExtendedStore interface {
	ReadRetentionSnapshot(context.Context, string, string) (state.RetentionSnapshot, error)
	CommitQuarantineRelocation(context.Context, string, string, string, func(state.RetentionSnapshot) (*state.QuarantineRelocation, error)) error
	ReplaceRecoveryChallenge(context.Context, string, string, rescueproof.Challenge, time.Time) error
	CancelRecoveryChallenge(context.Context, string, string) error
}

type recoveryReceiptVerifier struct {
	db          recoveryReceiptStore
	key         ed25519.PublicKey
	fingerprint string
}

func configureRecoveryReceiptVerifier(opts StageArchiveOptions, db inventoryStore, scope string) (*recoveryReceiptVerifier, error) {
	if opts.RecoveryVerifier == "" {
		return nil, nil
	}
	raw, err := hex.DecodeString(opts.RecoveryVerifier)
	writer, ok := db.(recoveryReceiptStore)
	if len(raw) != ed25519.PublicKeySize || err != nil || opts.RecoveryVerifier != strings.ToLower(opts.RecoveryVerifier) ||
		scope == "" || opts.StackStageDirectory == "" || !ok {
		return nil, errors.New("recovery receipts require a lowercase hexadecimal Ed25519 public key, scoped stack backup, and durable state")
	}
	sum := sha256.Sum256(raw)
	return &recoveryReceiptVerifier{db: writer, key: ed25519.PublicKey(raw), fingerprint: hex.EncodeToString(sum[:])}, nil
}

func (e *stagedArchiveEndpoints) receiptRequest(w http.ResponseWriter, r *http.Request) bool {
	switch {
	case e.verifier == nil:
		problem(w, http.StatusNotFound, "Recovery receipt verification is not enrolled")
	case !e.settings.acceptsMutation(r):
		problem(w, http.StatusForbidden, "Use the configured controller origin")
	case !state.ValidStageID(r.PathValue("id")):
		problem(w, http.StatusBadRequest, "Select a recorded sealed backup")
	default:
		return true
	}
	return false
}

func (e *stagedArchiveEndpoints) issueRecoveryChallenge(w http.ResponseWriter, r *http.Request) {
	if !e.receiptRequest(w, r) {
		return
	}
	var input struct {
		CiphertextSHA256  string `json:"ciphertextSHA256"`
		StageJobID        string `json:"stageJobId,omitempty"`
		StageReviewSHA256 string `json:"stageReviewSha256,omitempty"`
		Replace           bool   `json:"replace,omitempty"`
	}
	if !decodeInventory(w, r, &input) {
		return
	}
	var nonce [32]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not create recovery challenge")
		return
	}
	now := time.Now()
	challenge := rescueproof.Challenge{
		Nonce: hex.EncodeToString(nonce[:]), Scope: e.scope, ArchiveSHA256: input.CiphertextSHA256,
		IssuedAt: now.Unix(), ExpiresAt: now.Add(15 * time.Minute).Unix(), Profile: e.config.RecoveryProfile,
		StageJobID: input.StageJobID, StageReviewSHA256: input.StageReviewSHA256,
	}
	if !challenge.ValidAt(now) {
		problem(w, http.StatusBadRequest, "Select a sealed backup with its recorded fingerprint")
		return
	}
	id := r.PathValue("id")
	if challenge.StageBound() {
		if !e.checkPreparedChallenge(w, r, id, challenge) {
			return
		}
		now = time.Now()
		challenge.IssuedAt, challenge.ExpiresAt = now.Unix(), now.Add(15*time.Minute).Unix()
	}
	ext, hasExt := e.verifier.db.(recoveryReceiptExtendedStore)
	if input.Replace && hasExt {
		if err := ext.ReplaceRecoveryChallenge(r.Context(), id, e.verifier.fingerprint, challenge, now); err != nil {
			e.receiptError(w, err)
			return
		}
		respondJSON(w, http.StatusCreated, challenge)
		return
	}
	if err := e.verifier.db.IssueRecoveryChallenge(r.Context(), id, e.verifier.fingerprint, challenge, now); err != nil {
		if errors.Is(err, state.ErrRecoveryChallengeChanged) {
			active, readErr := e.verifier.db.PendingRecoveryChallenge(r.Context(), id, e.verifier.fingerprint, challenge, time.Now())
			if readErr == nil {
				respondJSON(w, http.StatusOK, active)
				return
			}
			err = readErr
		}
		e.receiptError(w, err)
		return
	}
	respondJSON(w, http.StatusCreated, challenge)
}

func (e *stagedArchiveEndpoints) cancelRecoveryChallenge(w http.ResponseWriter, r *http.Request) {
	if !e.receiptRequest(w, r) {
		return
	}
	if !noRequestBody(w, r) {
		return
	}
	ext, ok := e.verifier.db.(recoveryReceiptExtendedStore)
	if !ok {
		problem(w, http.StatusNotFound, "Recovery challenge cancellation is not supported")
		return
	}
	if err := ext.CancelRecoveryChallenge(r.Context(), r.PathValue("id"), e.verifier.fingerprint); err != nil {
		e.receiptError(w, err)
		return
	}
	respondJSON(w, http.StatusOK, struct {
		Cancelled bool `json:"cancelled"`
	}{true})
}

func (e *stagedArchiveEndpoints) checkPreparedChallenge(w http.ResponseWriter, r *http.Request, id string, c rescueproof.Challenge) bool {
	if e.config.RescueMailbox == "" {
		problem(w, http.StatusConflict, "The staged job is not enrolled")
		return false
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	eligible, err := e.rescueStageEligible(ctx, id, c.ArchiveSHA256)
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not check the active backup enrollment")
		return false
	}
	if !eligible {
		problem(w, http.StatusConflict, "Select the matching sealed backup in the active vault")
		return false
	}
	report, err := rescuestage.Call(ctx, e.config.RescueMailbox, rescuestage.Request{
		Action: rescuestage.Status, JobID: c.StageJobID, BackupID: id, CiphertextSHA256: c.ArchiveSHA256,
		ReviewSHA256: c.StageReviewSHA256, Profile: e.rescueWorkerProfile(),
	})
	if errors.Is(err, rescuestage.ErrUnavailable) {
		problem(w, http.StatusServiceUnavailable, "The staging worker did not confirm the prepared job")
		return false
	}
	if err != nil || report.Outcome == nil || report.Outcome.State != "prepared" {
		problem(w, http.StatusConflict, "The staging worker has no prepared result for this exact job and review")
		return false
	}
	return true
}

func (e *stagedArchiveEndpoints) acceptRecoveryReceipt(w http.ResponseWriter, r *http.Request) {
	if !e.receiptRequest(w, r) {
		return
	}
	var receipt rescueproof.Receipt
	if !decodeInventory(w, r, &receipt) {
		return
	}
	// The signed fields are checked here; the exact independently issued
	// challenge is compared and consumed atomically in the state store below.
	if receipt.Challenge.Scope != e.scope || receipt.Challenge.Profile != e.config.RecoveryProfile || !rescueproof.Verify(receipt, receipt.Challenge, e.verifier.key, time.Now()) {
		problem(w, http.StatusConflict, "The receipt is invalid, out of scope, or expired")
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
	id := r.PathValue("id")
	copyStatus, err := checkVaultCopyWithLimit(ctx, e.config.VaultDirectory, id+".age", receipt.Challenge.ArchiveSHA256, e.maxCiphertextBytes())
	if err != nil || copyStatus != "matches" {
		problem(w, http.StatusConflict, "The stored backup could not be matched to this receipt")
		return
	}
	if err := e.verifier.db.RecordRecoveryReceipt(ctx, id, e.verifier.fingerprint, receipt, time.Now()); err != nil {
		e.receiptError(w, err)
		return
	}
	respondJSON(w, http.StatusOK, struct {
		Profile     string `json:"profile"`
		CompletedAt int64  `json:"completedAt"`
	}{receipt.Profile, receipt.CompletedAt})
}

func (e *stagedArchiveEndpoints) receiptError(w http.ResponseWriter, err error) {
	if errors.Is(err, state.ErrRecoveryChallengeChanged) {
		problem(w, http.StatusConflict, "No matching recovery challenge is available. Wait for any in-flight challenge to expire before requesting a replacement.")
		return
	}
	problem(w, http.StatusServiceUnavailable, "Could not record recovery evidence")
}

func (e *stagedArchiveEndpoints) loadRecoveryEvidence(ctx context.Context, entries []archiveHistoryEntry) error {
	if e.verifier == nil {
		return nil
	}
	for i := range entries {
		item := &entries[i]
		item.RecoveryEvidenceAvailable = item.RetentionScope == e.scope && item.Status == "sealed" &&
			item.CiphertextSHA256 != ""
		if item.RecoveryEvidenceAvailable {
			item.RecoveryProfile = rescueproof.Challenge{Profile: e.config.RecoveryProfile}.RequiredProfile()
		}
	}
	id, receipt, err := e.verifier.db.LatestRecoveryReceipt(ctx, e.scope, e.verifier.fingerprint)
	if err != nil {
		return err
	}
	return e.attachRecoveryEvidence(entries, id, receipt, time.Now())
}

func (e *stagedArchiveEndpoints) attachRecoveryEvidence(entries []archiveHistoryEntry, id string, receipt rescueproof.Receipt, now time.Time) error {
	if id == "" {
		return nil
	}
	completed := time.Unix(receipt.CompletedAt, 0).UTC()
	// A past challenge can be expired now. Verify at the recorded completion
	// instead of presenting an expired challenge as usable again.
	if receipt.Challenge.Scope != e.scope || receipt.Challenge.Profile != e.config.RecoveryProfile || completed.After(now) ||
		!rescueproof.Verify(receipt, receipt.Challenge, e.verifier.key, completed) {
		return errors.New("stored recovery evidence failed verification")
	}
	for i := range entries {
		if entries[i].ID == id && entries[i].RetentionScope == e.scope &&
			entries[i].CiphertextSHA256 == receipt.Challenge.ArchiveSHA256 && entries[i].Status == "sealed" {
			entries[i].RecoveryVerifiedAt = &completed
			entries[i].RecoveryVerifiedStageJob = receipt.Challenge.StageJobID
			entries[i].RecoveryVerifiedStageReview = receipt.Challenge.StageReviewSHA256
			break
		}
	}
	return nil
}
