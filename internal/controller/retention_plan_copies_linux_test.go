//go:build linux

package controller

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/rescueproof"
)

// verifiedKeeperFixture seals three archives, oldest first, and records a
// signed recovery receipt for the newest one.
func verifiedKeeperFixture(t *testing.T) quarantineFixture {
	t.Helper()
	f := newAgedQuarantineFixture(t, nil, []string{"oldest", "middle", "keeper"},
		map[string]bool{"oldest": true, "middle": true, "keeper": true}, time.Minute)
	c := assertDecoded[rescueproof.Challenge](t, inventoryRequest(t, f.h, http.MethodPost, "/staged-archives/keeper/recovery-challenge",
		map[string]string{"ciphertextSHA256": f.digests["keeper"]}, inventoryOrigin, true), http.StatusCreated)
	proof, err := rescueproof.Sign(c, f.private, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	assertStatus(t, inventoryRequest(t, f.h, http.MethodPost, "/staged-archives/keeper/recovery-receipt", proof, inventoryOrigin, true), http.StatusOK)
	return f
}

func (f quarantineFixture) review(t *testing.T) retentionPlanResult {
	t.Helper()
	return assertDecoded[retentionPlanResult](t, inventoryRequest(t, f.h, http.MethodPost, "/retention-plan", nil, inventoryOrigin, true), http.StatusOK)
}

func TestRetentionPlanSkipsMissingCopies(t *testing.T) {
	f := verifiedKeeperFixture(t)
	if err := os.Remove(filepath.Join(f.opts.VaultDirectory, "oldest.age")); err != nil {
		t.Fatal(err)
	}
	plan := f.review(t)
	if plan.Status != "reviewable" || plan.Candidate == nil || plan.Candidate.ID != "middle" || !slices.Equal(plan.MissingCopies, []string{"oldest"}) {
		t.Fatalf("missing oldest copy was not skipped: %+v", plan)
	}
	if err := os.Remove(filepath.Join(f.opts.VaultDirectory, "middle.age")); err != nil {
		t.Fatal(err)
	}
	plan = f.review(t)
	if plan.Candidate != nil || plan.Reason != "candidate-copy-not-confirmed" || len(plan.MissingCopies) != 2 {
		t.Fatalf("review with every candidate missing: %+v", plan)
	}
}

func TestRetentionPlanStopsOnChangedCopies(t *testing.T) {
	f := verifiedKeeperFixture(t)
	if err := os.WriteFile(filepath.Join(f.opts.VaultDirectory, "oldest.age"), []byte("changed bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	if plan := f.review(t); plan.Candidate != nil || plan.Reason != "candidate-copy-not-confirmed" {
		t.Fatalf("review accepted a changed candidate: %+v", plan)
	}
	if err := os.WriteFile(filepath.Join(f.opts.VaultDirectory, "keeper.age"), []byte("changed keeper"), 0600); err != nil {
		t.Fatal(err)
	}
	if plan := f.review(t); plan.Candidate != nil || plan.Reason != "keeper-copy-not-confirmed" {
		t.Fatalf("review accepted a changed keeper: %+v", plan)
	}
	quarantine := filepath.Join(f.opts.VaultDirectory, quarantineDir)
	if err := os.Mkdir(quarantine, 0755); err != nil {
		t.Fatal(err)
	}
	assertStatus(t, inventoryRequest(t, f.h, http.MethodPost, "/retention-plan", nil, inventoryOrigin, true), http.StatusServiceUnavailable)
}
