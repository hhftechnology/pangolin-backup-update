package controller

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/hhftechnology/pangolin-backup-update/internal/rescueproof"
)

func TestRetentionPlanKeepsVerifiedBackupsAndChecksExactCopies(t *testing.T) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	opts := StageArchiveOptions{
		ID: "keeper", Recipient: key.Recipient().String(),
		StageDirectory: t.TempDir(), VaultDirectory: t.TempDir(), StackStageDirectory: t.TempDir(), SQLiteSourceDirectory: t.TempDir(),
		RetentionScopeID: "retention-review", RetentionKeep: "1", RecoveryVerifier: hex.EncodeToString(public), RetentionQuarantine: "1",
	}
	for _, path := range []string{opts.StageDirectory, opts.VaultDirectory, opts.StackStageDirectory, opts.SQLiteSourceDirectory} {
		if err := os.Chmod(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	h, e := inventoryFixture(t, InventoryOptions{StageArchive: opts})
	ciphertexts := make(map[string]string)
	paths := make(map[string]string)
	for _, id := range []string{"older", "held", "keeper"} {
		ciphertext := []byte("sandbox vault copy for " + id)
		digest := sha256.Sum256(ciphertext)
		ciphertexts[id] = hex.EncodeToString(digest[:])
		paths[id] = filepath.Join(opts.VaultDirectory, id+".age")
		if err := os.WriteFile(paths[id], ciphertext, 0600); err != nil {
			t.Fatal(err)
		}
		now := time.Now().Add(-time.Minute)
		if err := e.archive.db.ReserveScopedStageArchive(t.Context(), id, now, e.archive.scope); err != nil {
			t.Fatal(err)
		}
		if err := e.archive.db.FinishStageArchive(t.Context(), id, ciphertexts[id], now); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.archive.db.SetStageArchiveProtection(t.Context(), "held", ciphertexts["held"], true); err != nil {
		t.Fatal(err)
	}
	const route = "/retention-plan"
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, route, nil, inventoryOrigin, false), http.StatusUnauthorized)
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, route, nil, "https://elsewhere.example.test", true), http.StatusForbidden)
	review := func() retentionPlanResult {
		t.Helper()
		return assertDecoded[retentionPlanResult](t, inventoryRequest(t, h, http.MethodPost, route, nil, inventoryOrigin, true), http.StatusOK)
	}
	if plan := review(); plan.Status != "held" || plan.Reason != "fresh-keeper-rehearsal-required" || plan.Candidate != nil {
		t.Fatalf("proved readiness without rehearsal: %+v", plan)
	}
	const prefix = "/staged-archives/keeper/"
	c := assertDecoded[rescueproof.Challenge](t, inventoryRequest(t, h, http.MethodPost, prefix+"recovery-challenge",
		map[string]string{"ciphertextSHA256": ciphertexts["keeper"]}, inventoryOrigin, true), http.StatusCreated)
	proof, err := rescueproof.Sign(c, private, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, prefix+"recovery-receipt", proof, inventoryOrigin, true), http.StatusOK)
	plan := review()
	if plan.Status != "reviewable" || plan.AnchorID != "keeper" || plan.Candidate == nil ||
		plan.Candidate.ID != "older" || plan.Candidate.Digest != ciphertexts["older"] || len(plan.Fingerprint) != 64 {
		t.Fatalf("wrong retention review: %+v", plan)
	}
	if stale, err := e.archive.buildRetentionPlan(t.Context(), time.Now().Add(8*24*time.Hour)); err != nil ||
		stale.Status != "held" || stale.Reason != "fresh-keeper-rehearsal-required" {
		t.Fatalf("trusted expired rehearsal: %+v, %v", stale, err)
	}
	move := map[string]string{"ciphertextSHA256": ciphertexts["older"], "planSHA256": plan.Fingerprint, "confirmArchive": "older.age"}
	const moveRoute = "/staged-archives/older/quarantine"
	const undoRoute = "/staged-archives/older/return-from-quarantine"
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, moveRoute, move, inventoryOrigin, false), http.StatusUnauthorized)
	if err := e.archive.db.SetStageArchiveProtection(t.Context(), "older", ciphertexts["older"], true); err != nil {
		t.Fatal(err)
	}
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, moveRoute, move, inventoryOrigin, true), http.StatusConflict)
	if err := e.archive.db.SetStageArchiveProtection(t.Context(), "older", ciphertexts["older"], false); err != nil {
		t.Fatal(err)
	}
	got := assertDecoded[stageArchiveResponse](t, inventoryRequest(t, h, http.MethodPost, moveRoute, move, inventoryOrigin, true), http.StatusOK)
	if !got.History[2].Quarantined || got.History[2].RecoveryEvidenceAvailable {
		t.Fatalf("moved archive was not quarantined: %+v", got.History[2])
	}
	if _, err := os.Stat(paths["older"]); !os.IsNotExist(err) {
		t.Fatalf("old active path still exists: %v", err)
	}
	if status := review(); status.Status != "nothing-to-review" {
		t.Fatalf("quarantined archive was selected again: %+v", status)
	}
	returnInput := map[string]string{"ciphertextSHA256": ciphertexts["older"], "confirmArchive": "older.age"}
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, undoRoute, returnInput, inventoryOrigin, true), http.StatusOK)
	if data, err := os.ReadFile(paths["older"]); err != nil || string(data) != "sandbox vault copy for older" {
		t.Fatalf("undo lost the archive: %v", err)
	}
	if err := os.WriteFile(paths["older"], []byte("replacement file"), 0600); err != nil {
		t.Fatal(err)
	}
	if current := review(); current.Status != "held" || current.Reason != "candidate-copy-not-confirmed" {
		t.Fatalf("trusted replaced candidate: %+v", current)
	}
	if err := os.WriteFile(paths["keeper"], []byte("corrupted keeper"), 0600); err != nil {
		t.Fatal(err)
	}
	if current := review(); current.Status != "held" || current.Reason != "keeper-copy-not-confirmed" {
		t.Fatalf("trusted replaced keeper: %+v", current)
	}
	for _, path := range paths {
		if _, err := os.Stat(path); err != nil {
			t.Fatal("retention altered the vault", err)
		}
	}
}
