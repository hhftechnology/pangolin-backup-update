//go:build linux

package controller

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/rescueproof"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

type draftRead struct {
	inventoryStore
	reads   int
	invalid bool
}

func (s *draftRead) Rehearsal(ctx context.Context) (*state.RehearsalDraft, error) {
	d, err := s.inventoryStore.Rehearsal(ctx)
	if err != nil || d == nil {
		return d, err
	}
	s.reads++
	if s.invalid {
		d.InventoryIdentitySHA256 = "invalid"
	} else if s.reads == 2 {
		d.Stale = true
	}
	return d, nil
}

type receiptRead struct {
	recoveryReceiptStore
	at int
}

func (s *receiptRead) LatestRecoveryReceipt(ctx context.Context, scope, verifier string) (string, rescueproof.Receipt, error) {
	s.at--
	if s.at == 0 {
		return "", rescueproof.Receipt{}, errors.New("private receipt failure")
	}
	return s.recoveryReceiptStore.LatestRecoveryReceipt(ctx, scope, verifier)
}

func TestMigrationGateRequiresConsistentReceiptAndDraft(t *testing.T) {
	f := newMigrationFlow(t)
	store, archive := f.e.db, f.e.archive
	receipts := archive.verifier.db
	for _, n := range []int{1, 2} {
		archive.verifier.db = &receiptRead{receipts, n}
		readGate(t, f, 503)
		archive.verifier.db = receipts
	}
	f.e.db = &draftRead{inventoryStore: store}
	readGate(t, f, 409)
	f.e.db = &draftRead{inventoryStore: store, invalid: true}
	readGate(t, f, 503)
	f.e.db = store
	if f.e.jobs.review.digest != "" {
		t.Fatal("failed gate created an actionable review")
	}
	f.gate(t)
}

func TestMoveRefusesUnrecordedOrPreviouslyCompletedCutover(t *testing.T) {
	f := newMigrationFlow(t)
	src := newFakeSSH(t, probeAnswer(readyHostFacts))
	dst := newFakeSSH(t, probeAnswer(readyHostFacts))
	redirectMoves(t, map[string]*fakeSSH{f.src.IP: src, f.dst.IP: dst})
	gate := f.gate(t)
	body := map[string]any{
		"planSha256": gate.PlanSHA256, "dashboard": f.dashboard,
		"sourceKey": src.clientPEM, "destinationKey": dst.clientPEM, "token": "synthetic",
	}
	assertStatus(t, f.post(t, "/preflight", body), 400)
	body["confirmation"] = "MOVE " + f.dst.IP
	body["confirmedAccess"] = testAccess
	f.e.jobs.review.access = testAccess
	previous := moveStatus{Revision: 1, Outcome: "complete", Changed: 2}
	f.e.jobs.Move = previous
	assertStatus(t, f.post(t, "", body), 409)
	if f.e.jobs.Move != previous || HostOperationRunning() {
		t.Fatal("completed move was replaced or operation slot leaked")
	}
	previous.Outcome = "restored"
	f.e.jobs.Move = previous
	f.e.jobs.path = filepath.Join(t.TempDir(), "absent", "history")
	assertStatus(t, f.post(t, "", body), 503)
	if f.e.jobs.Move != previous || HostOperationRunning() || len(src.ran())+len(dst.ran()) != 0 {
		t.Fatal("move started despite a failed history write")
	}
	if f.e.jobs.review.digest != "" {
		t.Fatal("a failed start must require a new review")
	}
}

func TestMoveChecksDestinationAndIgnoresUnrelatedDomains(t *testing.T) {
	f := newMigrationFlow(t)
	f.gate(t)
	d, err := f.e.db.Rehearsal(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	store := f.e.db
	f.e.db = alteredInventory{inventoryStore: store, host: func(h state.Host) (state.Host, error) {
		if h.ID == f.dst.ID {
			return h, state.ErrInventoryMissing
		}
		return h, nil
	}}
	if _, ok := f.e.movePlan(t.Context(), d, f.e.jobs.review, f.dashboard); ok {
		t.Fatal("move allowed without receiver")
	}
	f.e.db = alteredInventory{inventoryStore: store, domains: func(ds []state.Domain) ([]state.Domain, error) {
		return append(ds, state.Domain{HostID: f.dst.ID, Name: "unrelated.example.org"}), nil
	}}
	plan, ok := f.e.movePlan(t.Context(), d, f.e.jobs.review, f.dashboard)
	if !ok || len(plan.records) != 2 {
		t.Fatal("move included unrelated records or refused the reviewed records")
	}
}
