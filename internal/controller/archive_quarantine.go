package controller

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

const quarantineDir = ".pabu-retention-quarantine"

var errQuarantineConflict = errors.New("archive or retention review changed")

func (e *stagedArchiveEndpoints) markQuarantined(entries []archiveHistoryEntry) error {
	return e.markQuarantinedMode(entries, true)
}

func (e *stagedArchiveEndpoints) markQuarantinedBestEffort(entries []archiveHistoryEntry) error {
	return e.markQuarantinedMode(entries, false)
}

func (e *stagedArchiveEndpoints) markQuarantinedMode(entries []archiveHistoryEntry, strict bool) (resultErr error) {
	if e.config.VaultDirectory == "" || e.scope == "" {
		return nil
	}
	root, err := os.OpenRoot(e.config.VaultDirectory)
	if err != nil {
		return fmt.Errorf("read quarantine state: %w", err)
	}
	defer func() { resultErr = errors.Join(resultErr, root.Close()) }()
	dir, err := root.Lstat(quarantineDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil || !dir.IsDir() || dir.Mode().Perm()&0077 != 0 {
		return errors.New("quarantine is not a private directory")
	}
	for i := range entries {
		entry := &entries[i]
		if entry.RetentionScope != e.scope || entry.Status != "sealed" || entry.Substatus == "retired" || !state.ValidStageID(entry.ID) {
			continue
		}
		flag, err := root.Lstat(quarantineDir + "/" + entry.ID + ".age")
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil || !flag.Mode().IsRegular() || flag.Mode().Perm()&0077 != 0 {
			if strict {
				return errors.New("quarantine contains an unrecognized archive entry")
			}
			entry.QuarantineFault, entry.RecoveryEvidenceAvailable = true, false
			continue
		}
		// A duplicate in both locations is never silently counted as a keeper.
		if _, err := root.Lstat(entry.ID + ".age"); !errors.Is(err, fs.ErrNotExist) {
			if strict {
				return errors.New("the same archive appears in both vault locations")
			}
			entry.QuarantineFault, entry.RecoveryEvidenceAvailable = true, false
			continue
		}
		entry.Quarantined, entry.RecoveryEvidenceAvailable = true, false
	}
	return nil
}

func (e *stagedArchiveEndpoints) quarantineArchive(w http.ResponseWriter, r *http.Request) {
	e.relocateArchive(w, r, false)
}

func (e *stagedArchiveEndpoints) returnArchive(w http.ResponseWriter, r *http.Request) {
	e.relocateArchive(w, r, true)
}

func (e *stagedArchiveEndpoints) relocateArchive(w http.ResponseWriter, r *http.Request, restore bool) {
	if e.config.RetentionQuarantine != "1" || e.verifier == nil || e.scope == "" {
		problem(w, http.StatusNotFound, "Reversible retention quarantine is not enabled")
		return
	}
	if !e.settings.acceptsMutation(r) {
		problem(w, http.StatusForbidden, "Manage retention from the configured controller origin")
		return
	}
	var input struct {
		CiphertextSHA256 string `json:"ciphertextSHA256"`
		PlanSHA256       string `json:"planSHA256,omitempty"`
		ConfirmArchive   string `json:"confirmArchive"`
	}
	if !decodeInventory(w, r, &input) {
		return
	}
	id := r.PathValue("id")
	if !state.ValidStageID(id) || input.ConfirmArchive != id+".age" || !isRetentionDigest(input.CiphertextSHA256) ||
		(restore && input.PlanSHA256 != "") || (!restore && !isRetentionDigest(input.PlanSHA256)) {
		problem(w, http.StatusBadRequest, "Confirm the exact archive and its recorded fingerprint")
		return
	}
	select {
	case e.slot <- struct{}{}:
		defer func() { <-e.slot }()
	default:
		problem(w, http.StatusConflict, "A backup or vault check is already running")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 16*time.Second)
	defer cancel()
	// Keep the database guard alive briefly after the filesystem deadline so
	// a client disconnect cannot release the guard while the rename returns.
	lockCtx, release := context.WithTimeout(context.WithoutCancel(ctx), 18*time.Second)
	defer release()
	err := e.runQuarantineRelocation(ctx, lockCtx, func(snapshot state.RetentionSnapshot) error {
		if !restore {
			plan, err := e.retentionPlanFrom(ctx, time.Now(), snapshot)
			if err != nil {
				return err
			}
			if plan.Candidate == nil || plan.Fingerprint != input.PlanSHA256 ||
				plan.Candidate.ID != id || plan.Candidate.Digest != input.CiphertextSHA256 {
				return errQuarantineConflict
			}
			return nil
		}
		for _, entry := range snapshot.History {
			if entry.ID == id && entry.RetentionScope == e.scope && entry.Status == "sealed" &&
				entry.Substatus != "retired" && entry.CiphertextSHA256 == input.CiphertextSHA256 {
				return nil
			}
		}
		return errQuarantineConflict
	}, func(state.RetentionSnapshot) (*state.QuarantineRelocation, error) {
		if err := moveVaultArchiveWithLimit(ctx, e.config.VaultDirectory, id+".age", input.CiphertextSHA256, restore, e.maxCiphertextBytes()); err != nil {
			return nil, err
		}
		return &state.QuarantineRelocation{ID: id, Digest: input.CiphertextSHA256, MovedAt: time.Now(), ReturnToVault: restore}, nil
	})
	if errors.Is(err, errQuarantineConflict) || errors.Is(err, state.ErrRetentionStateChanged) {
		problem(w, http.StatusConflict, "The retention plan or archive has changed. Refresh and review again.")
		return
	}
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "The file location could not be confirmed. Refresh before trying again.")
		return
	}
	e.respond(w, r.Context())
}

// runQuarantineRelocation runs expensive keeper/candidate vault hashing outside
// SQLite and then commits the rename under a short StateToken CAS transaction (M-2).
func (e *stagedArchiveEndpoints) runQuarantineRelocation(
	checkCtx, lockCtx context.Context,
	precheck func(state.RetentionSnapshot) error,
	commit func(state.RetentionSnapshot) (*state.QuarantineRelocation, error),
) error {
	if ext, ok := e.verifier.db.(recoveryReceiptExtendedStore); ok {
		snapshot, err := ext.ReadRetentionSnapshot(checkCtx, e.scope, e.verifier.fingerprint)
		if err != nil {
			return err
		}
		if err := precheck(snapshot); err != nil {
			return err
		}
		return ext.CommitQuarantineRelocation(lockCtx, e.scope, e.verifier.fingerprint, snapshot.StateToken, commit)
	}
	return e.verifier.db.WithQuarantineRelocation(lockCtx, e.scope, e.verifier.fingerprint, func(snapshot state.RetentionSnapshot) (*state.QuarantineRelocation, error) {
		if err := precheck(snapshot); err != nil {
			return nil, err
		}
		return commit(snapshot)
	})
}

func isRetentionDigest(s string) bool {
	if len(s) != 64 || s != strings.ToLower(s) {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// retireMissingArchive explicitly marks an archive whose file is confirmed
// missing from both vault and quarantine as retired in the ledger (M-7).
func (e *stagedArchiveEndpoints) retireMissingArchive(w http.ResponseWriter, r *http.Request) {
	ext := e.extDB()
	if ext == nil || e.scope == "" || e.config.VaultDirectory == "" {
		problem(w, http.StatusNotFound, "Scoped archive retirement is not enabled")
		return
	}
	if !e.settings.acceptsMutation(r) {
		problem(w, http.StatusForbidden, "Manage retention from the configured controller origin")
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
		problem(w, http.StatusBadRequest, "Confirm the exact missing archive and its recorded fingerprint")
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
	entry, err := ext.StageArchiveEntryByID(ctx, id)
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not read the archive identity")
		return
	}
	if entry == nil || entry.RetentionScope != e.scope || entry.Status != "sealed" || entry.Substatus == "retired" ||
		entry.CiphertextSHA256 != input.CiphertextSHA256 || entry.Protected {
		problem(w, http.StatusConflict, "Only an unprotected sealed archive in the active scope can be retired when missing")
		return
	}
	vaultStatus, err := checkVaultCopyWithLimit(ctx, e.config.VaultDirectory, id+".age", input.CiphertextSHA256, e.maxCiphertextBytes())
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not confirm the vault directory")
		return
	}
	if vaultStatus != "missing" {
		problem(w, http.StatusConflict, "The archive file is still present in the primary vault")
		return
	}
	rows := []archiveHistoryEntry{{StageArchiveEntry: *entry}}
	if err := e.markQuarantined(rows); err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not confirm the quarantine directory")
		return
	}
	if rows[0].Quarantined {
		problem(w, http.StatusConflict, "The archive file is present in quarantine and is not missing")
		return
	}
	if err := ext.RetireMissingArchive(ctx, id, e.scope, input.CiphertextSHA256, time.Now()); err != nil {
		problem(w, http.StatusConflict, "The archive entry changed or is protected")
		return
	}
	e.respond(w, r.Context())
}

// afterScheduledArchive runs once in the same worker that sealed the slot.
// It never runs for an already completed slot or for manual backups.
func (e *stagedArchiveEndpoints) afterScheduledArchive(ctx context.Context, id, digest string) error {
	if !state.IsScheduledArchiveID(id) || !isRetentionDigest(digest) {
		return errQuarantineConflict
	}
	moveCtx, done := context.WithTimeout(ctx, 16*time.Second)
	defer done()
	lockCtx, release := context.WithTimeout(context.WithoutCancel(ctx), 18*time.Second)
	defer release()
	var selected *retentionPlanTarget
	return e.runQuarantineRelocation(moveCtx, lockCtx, func(snapshot state.RetentionSnapshot) error {
		if len(snapshot.History) == 0 {
			return errQuarantineConflict
		}
		latest := snapshot.History[0]
		if latest.ID != id || latest.Status != "sealed" || latest.CiphertextSHA256 != digest || latest.RetentionScope != e.scope {
			// A newer reservation or a changed scope superseded this run.
			selected = nil
			return nil
		}
		plan, err := e.retentionPlanFrom(moveCtx, time.Now(), snapshot)
		if err != nil {
			return err
		}
		selected = plan.Candidate
		return nil
	}, func(state.RetentionSnapshot) (*state.QuarantineRelocation, error) {
		if selected == nil {
			return nil, nil
		}
		if err := moveVaultArchiveWithLimit(moveCtx, e.config.VaultDirectory, selected.ID+".age", selected.Digest, false, e.maxCiphertextBytes()); err != nil {
			return nil, err
		}
		return &state.QuarantineRelocation{ID: selected.ID, Digest: selected.Digest, MovedAt: time.Now()}, nil
	})
}
