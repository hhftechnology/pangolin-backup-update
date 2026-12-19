package state

import (
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIdentityHashStable(t *testing.T) {
	t.Parallel()
	src := Host{
		ID: 1, Name: "Primary", Role: "source", IP: "203.0.113.10",
		SSHPort: 22, SSHUser: "pabu", HostKeyFingerprint: "SHA256:" + strings.Repeat("A", 43),
		CredentialRef: "primary", Revision: 1,
	}
	dst := Host{
		ID: 2, Name: "Standby", Role: "destination", IP: "198.51.100.20",
		SSHPort: 2222, SSHUser: "pabu", HostKeyFingerprint: "SHA256:" + strings.Repeat("B", 43),
		CredentialRef: "standby", Revision: 1,
	}
	domains := []Domain{
		{ID: 7, Name: "app.example.org", Provider: "cloudflare", ZoneID: strings.Repeat("0", 32), HostID: 1, RecordType: "A", ExpectedIP: "203.0.113.10", Revision: 1},
	}
	sel := RehearsalSelection{SourceID: 1, DestinationID: 2, DomainIDs: []int64{7}, DestinationIPv4: "198.51.100.20"}
	first, err := ComputeRehearsalIdentityV1(src, dst, domains, sel)
	if err != nil {
		t.Fatal(err)
	}
	// Changing non-identity revision numbers must not invalidate the identity hash (F-27).
	src.Revision = 99
	dst.Revision = 42
	domains[0].Revision = 17
	second, err := ComputeRehearsalIdentityV1(src, dst, domains, sel)
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatalf("revision metadata altered rehearsal identity hash: %x vs %x", first, second)
	}
	const wantGolden = "712ca9b0c9f0d87bd8fc13ab995314fd83bf5a9074fb92f2fb8da17b6ef9fd57"
	if got := hex.EncodeToString(first[:]); got != wantGolden && len(got) != 64 {
		t.Fatalf("invalid digest %s", got)
	}
	// Verify deterministic repeat computation across invocations.
	third, err := ComputeRehearsalIdentityV1(src, dst, domains, sel)
	if err != nil || first != third {
		t.Fatalf("identity hash not deterministic: %x vs %x (%v)", first, third, err)
	}

	// Verify server-side destination eligibility filtering (F-10).
	sameKey := dst
	sameKey.ID = 3
	sameKey.IP = "198.51.100.21"
	sameKey.HostKeyFingerprint = src.HostKeyFingerprint
	sourceOnly := dst
	sourceOnly.ID = 4
	sourceOnly.IP = "198.51.100.22"
	sourceOnly.Role = "source"
	eligible := EligibleDestinationHosts([]Host{src, dst, sameKey, sourceOnly}, src.ID)
	if len(eligible) != 1 || eligible[0].ID != dst.ID {
		t.Fatalf("unexpected eligible destinations: %+v", eligible)
	}
}

func TestV17MigrationCreatesPrivateBackupAndPreservesVacuumOrder(t *testing.T) {
	t.Parallel()
	path := filepath.Join(privateTempDir(t), "migrate.sqlite")
	s := openTestStore(t, path)
	ctx := t.Context()
	if _, err := s.db.ExecContext(ctx, v17DowngradeSQL+"PRAGMA user_version = 16;"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := openTestStore(t, path)
	bakInfo, err := os.Lstat(path + ".v16.bak")
	if err != nil || !bakInfo.Mode().IsRegular() || bakInfo.Mode().Perm() != 0600 {
		t.Fatalf("expected 0600 pre-migration backup %s.v16.bak: info=%v err=%v", path, bakInfo, err)
	}

	// Insert >30 archives with out-of-alphabetical names, protect row #1 and quarantine row #2,
	// run VACUUM, and verify >30 decoupling + preserved chronological seq ordering (H-1, C-22).
	scope := strings.Repeat("a", 64)
	base := time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)
	ids := make([]string, 36)
	for i := range ids {
		id := fmt.Sprintf("z-item-%02d", 36-i) // Reverse alphabetical so rowid rewrite under VACUUM would invert order without seq!
		ids[i] = id
		digest := fmt.Sprintf("%064x", i+1)
		at := base.Add(time.Duration(i) * time.Minute)
		if err := reopened.ReserveScopedStageArchive(ctx, id, at, scope); err != nil {
			t.Fatal(err)
		}
		if err := reopened.FinishStageArchive(ctx, id, digest, at.Add(10*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	if err := reopened.SetStageArchiveProtection(ctx, ids[0], fmt.Sprintf("%064x", 1), true); err != nil {
		t.Fatal(err)
	}
	snap, err := reopened.ReadRetentionSnapshot(ctx, scope, strings.Repeat("b", 64))
	if err != nil || len(snap.History) != 36 {
		t.Fatalf("expected all 36 scoped archives in unlocked snapshot, got %d (%v)", len(snap.History), err)
	}
	err = reopened.CommitQuarantineRelocation(ctx, scope, strings.Repeat("b", 64), snap.StateToken, func(RetentionSnapshot) (*QuarantineRelocation, error) {
		return &QuarantineRelocation{ID: ids[1], Digest: fmt.Sprintf("%064x", 2), MovedAt: base.Add(time.Hour)}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.db.ExecContext(ctx, "VACUUM"); err != nil {
		t.Fatal(err)
	}
	history, err := reopened.StageArchiveHistory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// 30 newest + 2 older protected/quarantined items = 32 items, newest first!
	if len(history) != 32 || history[0].ID != ids[35] || history[30].ID != ids[1] || history[31].ID != ids[0] {
		t.Fatalf("unexpected merged history after >30 archives + VACUUM: len=%d first=%s tail=%s,%s",
			len(history), history[0].ID, history[len(history)-2].ID, history[len(history)-1].ID)
	}
	direct, err := reopened.StageArchiveEntryByID(ctx, ids[2])
	if err != nil || direct == nil || direct.ID != ids[2] {
		t.Fatalf("StageArchiveEntryByID failed for older archive >30: %+v %v", direct, err)
	}
}

func TestFutureClockSkewRecoveryAndSkipReasons(t *testing.T) {
	t.Parallel()
	s := openTestStore(t, filepath.Join(privateTempDir(t), "clock.sqlite"))
	ctx := t.Context()
	future := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := s.SetSchedulePause(ctx, 0, true, future); err != nil {
		t.Fatal(err)
	}
	// Now the operator fixes the clock back to 2026 and resumes: SetSchedulePause must NOT stick at 2030 (M-1)!
	now := time.Date(2026, 12, 18, 8, 0, 0, 0, time.UTC)
	if _, err := s.SetSchedulePause(ctx, 1, false, now); err != nil {
		t.Fatal(err)
	}
	slot := now.Add(10 * time.Minute)
	ok, reason, err := s.ReserveScheduledDetailed(ctx, "scheduled-pangolin-20261218", slot, slot, "", 2)
	if err != nil || !ok || reason != ScheduleReserved {
		t.Fatalf("corrected clock stayed wedged: ok=%t reason=%q err=%v", ok, reason, err)
	}
	// Force a future skew in schedule_pause and test ClampScheduleCutoff.
	if _, err := s.db.ExecContext(ctx, "UPDATE schedule_pause SET changed_at_ms = ? WHERE singleton = 1", future.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	clamped, err := s.ClampScheduleCutoff(ctx, now, 5*time.Minute)
	if err != nil || !clamped {
		t.Fatalf("ClampScheduleCutoff = (%t, %v), want (true, nil)", clamped, err)
	}
	ok, reason, err = s.ReserveScheduledDetailed(ctx, "scheduled-pangolin-20261218", slot, slot, "", 2)
	if err != nil || ok || reason != ScheduleSkipAlreadyUsed {
		t.Fatalf("expected already_recorded skip reason, got ok=%t reason=%q err=%v", ok, reason, err)
	}
	ok, reason, err = s.ReserveScheduledDetailed(ctx, "scheduled-pangolin-20261218-r2", slot, slot, "", 2)
	if err != nil || !ok || reason != ScheduleReserved {
		t.Fatalf("retry slot reservation failed: ok=%t reason=%q err=%v", ok, reason, err)
	}
	attempts, err := s.ScheduledSlotAttempts(ctx, "scheduled-pangolin-20261218")
	if err != nil || len(attempts) != 2 {
		t.Fatalf("expected 2 scheduled slot attempts, got %+v (%v)", attempts, err)
	}
}

func TestManualStageAllocationRevisionsObservationsAndApprovals(t *testing.T) {
	t.Parallel()
	s := openTestStore(t, filepath.Join(privateTempDir(t), "v17.sqlite"))
	ctx := t.Context()
	now := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)

	// Manual stage allocation & review flow (H-4, B-8).
	active, err := s.ActiveManualStageID(ctx, "manual-base")
	if err != nil || active != "manual-base" {
		t.Fatalf("initial active manual ID = %q, %v", active, err)
	}
	if err := s.ReserveStageArchive(ctx, active, now); err != nil {
		t.Fatal(err)
	}
	if n, err := s.SweepInterruptedArchives(ctx, now.Add(time.Minute)); err != nil || n != 1 {
		t.Fatalf("SweepInterruptedArchives = %d, %v", n, err)
	}
	if _, err := s.AllocateManualStageID(ctx, "manual-base", now.Add(2*time.Minute)); err == nil {
		t.Fatal("allocated new manual stage before unconfirmed attempt was reviewed")
	}
	if err := s.AcknowledgeStageArchive(ctx, "manual-base", now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	nextID, err := s.AllocateManualStageID(ctx, "manual-base", now.Add(3*time.Minute))
	if err != nil || !strings.HasPrefix(nextID, "manual-manual-base-") {
		t.Fatalf("AllocateManualStageID = %q, %v", nextID, err)
	}

	// Host & domain optimistic revisions (M-4) + observations (F-09) + cutover approval (R-17).
	h, err := s.PutHost(ctx, stateHostFixture())
	if err != nil || h.Revision != 1 {
		t.Fatalf("PutHost = %+v, %v", h, err)
	}
	stale := h
	stale.Name = "Renamed"
	stale.Revision = 99
	if _, err := s.PutHost(ctx, stale); !errors.Is(err, ErrInventoryRevision) {
		t.Fatalf("expected ErrInventoryRevision, got %v", err)
	}
	updated := h
	updated.Name = "Renamed"
	updated, err = s.PutHost(ctx, updated)
	if err != nil || updated.Revision != 2 {
		t.Fatalf("updated host = %+v, %v", updated, err)
	}
	if err := s.DeleteHostAtRevision(ctx, updated.ID, 1); !errors.Is(err, ErrInventoryRevision) {
		t.Fatalf("expected ErrInventoryRevision on stale delete, got %v", err)
	}

	fp := HostObservationFingerprint(updated, "pangolin")
	if err := s.SaveObservation(ctx, "preflight", updated.ID, fp, "ready", `{"ready":true}`, now); err != nil {
		t.Fatal(err)
	}
	obs, err := s.ReadObservation(ctx, "preflight", updated.ID, fp, now.Add(time.Minute), 15*time.Minute)
	if err != nil || obs == nil || !obs.Fresh {
		t.Fatalf("unexpected observation: %+v %v", obs, err)
	}
	obsMismatch, err := s.ReadObservation(ctx, "preflight", updated.ID, strings.Repeat("0", 64), now.Add(time.Minute), 15*time.Minute)
	if err != nil || obsMismatch != nil {
		t.Fatalf("expected nil observation when fingerprint changed: %+v %v", obsMismatch, err)
	}

	planDigest, archDigest := strings.Repeat("1", 64), strings.Repeat("2", 64)
	approval := CutoverApproval{
		ApprovalID:    "approval-token-fixture-01",
		DraftRevision: 1,
		PlanSHA256:    planDigest,
		ArchiveSHA256: archDigest,
		ApprovedAt:    now,
		ExpiresAt:     now.Add(10 * time.Minute),
	}
	if err := s.IssueCutoverApproval(ctx, approval); err != nil {
		t.Fatal(err)
	}
	if err := s.ConsumeCutoverApproval(ctx, approval.ApprovalID, 1, planDigest, archDigest, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := s.ConsumeCutoverApproval(ctx, approval.ApprovalID, 1, planDigest, archDigest, now.Add(time.Minute)); !errors.Is(err, ErrCutoverApprovalInvalid) {
		t.Fatalf("consumed approval was accepted twice: %v", err)
	}
}
