//go:build linux

package controller

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func TestBindRehearsalRecoveryRefusals(t *testing.T) {
	f := newMigrationFlow(t)
	draft, err := f.e.db.Rehearsal(t.Context())
	if err != nil || draft == nil || draft.RecoveryReference == nil {
		t.Fatalf("fixture draft has no recovery reference: %v", err)
	}
	ref := draft.RecoveryReference
	body := rehearsalRecoverySelection{Revision: draft.Revision, BackupID: ref.BackupID, Digest: ref.CiphertextSHA256,
		JobID: ref.StageJobID, Review: ref.StageReviewSHA256, CompletedAt: ref.CompletedAt}
	post := func(v any) int {
		return inventoryRequest(t, f.h, http.MethodPost, "/rehearsal-draft/recovery-reference", v, inventoryOrigin, true).Code
	}
	bad := body
	bad.Review = "ABC"
	if code := post(bad); code != http.StatusBadRequest {
		t.Errorf("malformed reference answered %d", code)
	}
	f.e.archive.slot <- struct{}{}
	if code := post(body); code != http.StatusConflict {
		t.Errorf("busy vault answered %d", code)
	}
	<-f.e.archive.slot
	// Attaching the same evidence again changes nothing and succeeds.
	if code := post(body); code != http.StatusNoContent {
		t.Errorf("binding the same reference twice answered %d", code)
	}
	wrong := body
	wrong.JobID = "another-job"
	if code := post(wrong); code != http.StatusConflict {
		t.Errorf("reference for another job answered %d", code)
	}

	vault := filepath.Join(f.e.archive.config.VaultDirectory, ref.BackupID+".age")
	if err := os.WriteFile(vault, []byte("replaced encrypted file"), 0600); err != nil {
		t.Fatal(err)
	}
	if code := post(body); code != http.StatusConflict {
		t.Errorf("binding over a changed vault copy answered %d", code)
	}

	h, _ := inventoryFixture(t, InventoryOptions{})
	rec := inventoryRequest(t, h, http.MethodPost, "/rehearsal-draft/recovery-reference", body, inventoryOrigin, true)
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "not enrolled") {
		t.Errorf("unenrolled controller answered %d: %s", rec.Code, rec.Body)
	}
}

func TestStoreBindRehearsalRecoveryChecks(t *testing.T) {
	f := newMigrationFlow(t)
	ctx := t.Context()
	db := f.e.db.(*state.Store)
	a := f.e.archive
	id, receipt, err := a.verifier.db.LatestRecoveryReceipt(ctx, a.scope, a.verifier.fingerprint)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := db.BindRehearsalRecovery(ctx, 7, a.scope, a.verifier.fingerprint, id, receipt, now); !errors.Is(err, state.ErrRehearsalRevision) {
		t.Errorf("bound to another revision: %v", err)
	}
	changed := receipt
	changed.CompletedAt--
	if err := db.BindRehearsalRecovery(ctx, 1, a.scope, a.verifier.fingerprint, id, changed, now); !errors.Is(err, state.ErrRecoveryChallengeChanged) {
		t.Errorf("bound a receipt that no longer matches: %v", err)
	}
	if err := db.BindRehearsalRecovery(ctx, 1, a.scope, a.verifier.fingerprint, "other", receipt, now); !errors.Is(err, state.ErrRecoveryChallengeChanged) {
		t.Errorf("bound to another backup: %v", err)
	}
	if err := db.BindRehearsalRecovery(ctx, 1, a.scope, a.verifier.fingerprint, id, receipt, now.Add(30*24*time.Hour)); !errors.Is(err, state.ErrRecoveryChallengeChanged) {
		t.Errorf("bound an old receipt: %v", err)
	}
	if err := db.BindRehearsalRecovery(ctx, 1, a.scope, a.verifier.fingerprint, id, receipt, now); err != nil {
		t.Errorf("rebinding the same reference: %v", err)
	}
}
