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

func (e *stagedArchiveEndpoints) markQuarantined(entries []archiveHistoryEntry) (resultErr error) {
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
		if entry.RetentionScope != e.scope || entry.Status != "sealed" || !state.ValidStageID(entry.ID) {
			continue
		}
		flag, err := root.Lstat(quarantineDir + "/" + entry.ID + ".age")
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil || !flag.Mode().IsRegular() || flag.Mode().Perm()&0077 != 0 {
			return errors.New("quarantine contains an unrecognized archive entry")
		}
		// A duplicate in both locations is never silently counted as a keeper.
		if _, err := root.Lstat(entry.ID + ".age"); !errors.Is(err, fs.ErrNotExist) {
			return errors.New("the same archive appears in both vault locations")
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
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	// Keep the database guard alive briefly after the filesystem deadline so
	// a client disconnect cannot release the guard while the rename returns.
	lockCtx, release := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer release()
	err := e.verifier.db.WithQuarantineRelocation(lockCtx, e.scope, e.verifier.fingerprint, func(snapshot state.RetentionSnapshot) (*state.QuarantineRelocation, error) {
		if !restore {
			plan, err := e.retentionPlanFrom(ctx, time.Now(), snapshot)
			if err != nil {
				return nil, err
			}
			if plan.Candidate == nil || plan.Fingerprint != input.PlanSHA256 ||
				plan.Candidate.ID != id || plan.Candidate.Digest != input.CiphertextSHA256 {
				return nil, errQuarantineConflict
			}
		} else {
			found := false
			for _, entry := range snapshot.History {
				if entry.ID == id && entry.RetentionScope == e.scope && entry.Status == "sealed" &&
					entry.CiphertextSHA256 == input.CiphertextSHA256 {
					found = true
					break
				}
			}
			if !found {
				return nil, errQuarantineConflict
			}
		}
		if err := moveVaultArchive(ctx, e.config.VaultDirectory, id+".age", input.CiphertextSHA256, restore); err != nil {
			return nil, err
		}
		return &state.QuarantineRelocation{ID: id, Digest: input.CiphertextSHA256, MovedAt: time.Now(), ReturnToVault: restore}, nil
	})
	if errors.Is(err, errQuarantineConflict) {
		problem(w, http.StatusConflict, "The retention plan or archive has changed. Refresh and review again.")
		return
	}
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "The file location could not be confirmed. Refresh before trying again.")
		return
	}
	e.respond(w, r.Context())
}

func isRetentionDigest(s string) bool {
	if len(s) != 64 || s != strings.ToLower(s) {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// afterScheduledArchive runs once in the same worker that sealed the slot.
// It never runs for an already completed slot or for manual backups.
func (e *stagedArchiveEndpoints) afterScheduledArchive(ctx context.Context, id, digest string) error {
	if !state.IsScheduledArchiveID(id) || !isRetentionDigest(digest) {
		return errQuarantineConflict
	}
	moveCtx, done := context.WithTimeout(ctx, 12*time.Second)
	defer done()
	lockCtx, release := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer release()
	return e.verifier.db.WithQuarantineRelocation(lockCtx, e.scope, e.verifier.fingerprint, func(snapshot state.RetentionSnapshot) (*state.QuarantineRelocation, error) {
		if len(snapshot.History) == 0 {
			return nil, errQuarantineConflict
		}
		latest := snapshot.History[0]
		if latest.ID != id || latest.Status != "sealed" || latest.CiphertextSHA256 != digest || latest.RetentionScope != e.scope {
			// A newer reservation or a changed scope superseded this run.
			return nil, nil
		}
		plan, err := e.retentionPlanFrom(moveCtx, time.Now(), snapshot)
		if err != nil || plan.Candidate == nil {
			return nil, err
		}
		if err := moveVaultArchive(moveCtx, e.config.VaultDirectory, plan.Candidate.ID+".age", plan.Candidate.Digest, false); err != nil {
			return nil, err
		}
		return &state.QuarantineRelocation{ID: plan.Candidate.ID, Digest: plan.Candidate.Digest, MovedAt: time.Now()}, nil
	})
}
