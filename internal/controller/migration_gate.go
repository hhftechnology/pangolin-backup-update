package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"slices"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/rescueproof"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

type migrationGate struct {
	Revision         int64    `json:"revision"`
	PlanSHA256       string   `json:"planSha256"`
	Recovery         string   `json:"recovery"`
	ArchiveSHA256    string   `json:"archiveSha256,omitempty"`
	ManagedDashboard string   `json:"managedDashboard,omitempty"`
	CutoverAllowed   bool     `json:"cutoverAllowed"`
	Blockers         []string `json:"blockers"`
	// SourceIPv4 and DestinationIPv4 are the public service addresses a
	// move would check and point DNS at. Empty means the host has none a
	// move may use, such as a private SSH address with no enrolled
	// serviceIPv4.
	SourceIPv4      string `json:"sourceServiceIpv4,omitempty"`
	DestinationIPv4 string `json:"destinationServiceIpv4,omitempty"`
	// MoveMode is the saved draft's mode: automatic or manual.
	MoveMode string `json:"moveMode"`
}

// readMigrationGate binds a review to an exact saved revision, effective
// project and rechecked isolated receipt. It cannot approve or run cutover.
func (e *inventoryEndpoints) readMigrationGate(w http.ResponseWriter, r *http.Request) {
	revision, ok := requestID(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	r = r.WithContext(ctx)
	draft := e.currentRehearsal(w, r, revision)
	if draft == nil {
		return
	}
	saved, err := e.settings.db.Get(ctx)
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not read the current Compose project")
		return
	}
	project := e.settings.effective(saved).Project
	result := migrationGate{
		Revision: revision, Recovery: "not-attached",
		Blockers: append(slices.Clone(draft.Blockers), "destination_service_verification_required"),
	}
	var proofSignature string
	if ref := draft.RecoveryReference; ref != nil {
		result.Recovery = "not-current"
		archive := e.archive
		if archive != nil && archive.verifier != nil {
			select {
			case archive.slot <- struct{}{}:
				defer func() { <-archive.slot }()
			default:
				problem(w, http.StatusConflict, "A backup or vault operation is already running")
				return
			}
			proofSignature, err = archive.recheckGateRecovery(ctx, *ref)
			if err != nil {
				problem(w, http.StatusServiceUnavailable, "Could not recheck the attached recovery evidence")
				return
			}
			if proofSignature != "" {
				result.Recovery, result.ArchiveSHA256 = "isolated-only", ref.CiphertextSHA256
				result.Blockers = slices.DeleteFunc(result.Blockers, func(reason string) bool { return reason == "verified_restore_required" })
			}
		}
	}
	latest, err := e.settings.db.Get(ctx)
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not recheck the current Compose project")
		return
	}
	current := e.currentRehearsal(w, r, revision)
	if current == nil {
		return
	}
	if current.InventoryIdentitySHA256 != draft.InventoryIdentitySHA256 || !sameRecoveryReference(current.RecoveryReference, draft.RecoveryReference) ||
		e.settings.effective(latest).Project != project {
		problem(w, http.StatusConflict, "The rehearsal or project changed; review it again")
		return
	}
	if !isRetentionDigest(draft.InventoryIdentitySHA256) {
		problem(w, http.StatusServiceUnavailable, "Could not identify the saved rehearsal")
		return
	}
	result.PlanSHA256 = e.moveDigest(draft, project, proofSignature)
	if result.PlanSHA256 == "" {
		problem(w, http.StatusServiceUnavailable, "Could not identify the migration review")
		return
	}
	if proofSignature != "" {
		if checks, valid := parseMoveChecks(e.moveChecksJSON, draft); valid {
			result.ManagedDashboard = checks.Dashboard
		} else {
			result.Blockers = append(result.Blockers, "managed_route_checks_required")
		}
	}
	result.MoveMode = apiMoveMode(draft.Selection.MoveMode)
	switch {
	case !e.offersMoveMode(draft.Selection.MoveMode):
		// PABU_MOVE_MODES changed after the draft was saved.
		result.ManagedDashboard = ""
		result.Blockers = append(result.Blockers, "move_mode_not_offered")
	case draft.Selection.MoveMode == state.MoveManual:
		// A manual move runs nothing here, so no managed review is kept.
		result.ManagedDashboard = ""
		result.Blockers = append(result.Blockers, "manual_move_selected")
	}
	if src, err := e.db.Host(ctx, draft.Selection.SourceID); err == nil {
		result.SourceIPv4 = serviceAddress(src, e.enrollments)
	}
	if dst, err := e.db.Host(ctx, draft.Selection.DestinationID); err == nil {
		result.DestinationIPv4 = serviceAddress(dst, e.enrollments)
	}
	e.rememberMoveReview(draft, result, project)
	respondJSON(w, http.StatusOK, result)
}

func (e *inventoryEndpoints) moveDigest(d *state.RehearsalDraft, project, signature string) string {
	payload, err := json.Marshal(struct {
		Revision                                  int64
		Identity, SavedAt, Project, Proof, Checks string
	}{d.Revision, d.InventoryIdentitySHA256, d.SavedAt, project, signature, e.moveChecksJSON})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(append([]byte("pabu:migration-gate:v2\x00"), payload...))
	return hex.EncodeToString(sum[:])
}

func sameRecoveryReference(a, b *state.RehearsalRecoveryReference) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func (e *stagedArchiveEndpoints) recheckGateRecovery(ctx context.Context, ref state.RehearsalRecoveryReference) (string, error) {
	id, receipt, err := e.verifier.db.LatestRecoveryReceipt(ctx, e.scope, e.verifier.fingerprint)
	if err != nil {
		return "", err
	}
	c := receipt.Challenge
	if id != ref.BackupID || c.Scope != e.scope || c.Profile != e.config.RecoveryProfile ||
		c.ArchiveSHA256 != ref.CiphertextSHA256 || c.StageJobID != ref.StageJobID || c.StageReviewSHA256 != ref.StageReviewSHA256 ||
		receipt.Profile != ref.Profile || receipt.CompletedAt != ref.CompletedAt || !c.StageBound() ||
		!state.RecentRehearsalRecovery(time.Now(), receipt) ||
		!rescueproof.Verify(receipt, c, e.verifier.key, time.Unix(receipt.CompletedAt, 0)) {
		return "", nil
	}
	entry, err := e.lookupArchiveEntry(ctx, id)
	if err != nil || entry == nil || entry.CiphertextSHA256 != ref.CiphertextSHA256 || entry.QuarantinedAt != nil {
		return "", err
	}
	if !e.enrolledSealedEntry(archiveHistoryEntry{StageArchiveEntry: *entry}) {
		return "", nil
	}
	// A copy also present inside quarantine is ambiguous. Lstat only; the
	// migration gate never changes archive state or filesystem contents.
	root, err := os.OpenRoot(e.config.VaultDirectory)
	if err != nil {
		return "", err
	}
	_, locationErr := root.Lstat(quarantineDir + "/" + id + ".age")
	if err := root.Close(); err != nil {
		return "", err
	}
	if !errors.Is(locationErr, fs.ErrNotExist) {
		return "", locationErr
	}
	status, err := checkVaultCopyWithLimit(ctx, e.config.VaultDirectory, id+".age", ref.CiphertextSHA256, e.maxCiphertextBytes())
	if err != nil || status != "matches" {
		return "", err
	}
	currentID, current, err := e.verifier.db.LatestRecoveryReceipt(ctx, e.scope, e.verifier.fingerprint)
	if err != nil || currentID != id || current != receipt || !state.RecentRehearsalRecovery(time.Now(), current) {
		return "", err
	}
	return current.Signature, nil
}
