package state

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func sealedScopedArchive(t *testing.T) (*Store, string, string, string) {
	t.Helper()
	ctx := t.Context()
	store := openTestStore(t, filepath.Join(privateTempDir(t), "relocation.sqlite"))
	scope, sum, verifier := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	at := time.Unix(1797500000, 0)
	if err := store.ReserveScopedStageArchive(ctx, "older", at, scope); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishStageArchive(ctx, "older", sum, at); err != nil {
		t.Fatal(err)
	}
	return store, scope, sum, verifier
}

func TestQuarantineRelocationRefusesUnprovableChanges(t *testing.T) {
	ctx := t.Context()
	store, scope, sum, verifier := sealedScopedArchive(t)
	move := func(change QuarantineRelocation) error {
		return store.WithQuarantineRelocation(ctx, scope, verifier, func(RetentionSnapshot) (*QuarantineRelocation, error) {
			return &change, nil
		})
	}
	commit := func(token string, change QuarantineRelocation) error {
		return store.CommitQuarantineRelocation(ctx, scope, verifier, token, func(RetentionSnapshot) (*QuarantineRelocation, error) {
			return &change, nil
		})
	}
	if err := commit("stale-token", QuarantineRelocation{ID: "older", Digest: sum}); !errors.Is(err, ErrRetentionStateChanged) {
		t.Fatalf("stale token accepted: %v", err)
	}
	for name, err := range map[string]error{
		"bad id with guard":      move(QuarantineRelocation{ID: "../older", Digest: sum}),
		"bad id with commit":     commit("", QuarantineRelocation{ID: "../older", Digest: sum}),
		"unknown archive":        move(QuarantineRelocation{ID: "missing", Digest: sum}),
		"other digest":           move(QuarantineRelocation{ID: "older", Digest: strings.Repeat("d", 64)}),
		"delete never moved one": move(QuarantineRelocation{ID: "older", Digest: sum, DeleteQuarantined: true}),
	} {
		if !errors.Is(err, ErrIntegrity) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A move with no time is stamped now, then can be returned to the vault.
	if err := move(QuarantineRelocation{ID: "older", Digest: sum}); err != nil {
		t.Fatal(err)
	}
	if err := move(QuarantineRelocation{ID: "older", Digest: sum, ReturnToVault: true}); err != nil {
		t.Fatal(err)
	}
	// A non-scope reader sees the whole history.
	snapshot, err := store.ReadRetentionSnapshot(ctx, "legacy", verifier)
	if err != nil || len(snapshot.History) != 1 {
		t.Fatalf("legacy snapshot: %+v %v", snapshot, err)
	}
}

func TestQuarantineRelocationReportsLedgerFailures(t *testing.T) {
	ctx := t.Context()
	store, scope, sum, verifier := sealedScopedArchive(t)
	move := func(change QuarantineRelocation) error {
		return store.WithQuarantineRelocation(ctx, scope, verifier, func(RetentionSnapshot) (*QuarantineRelocation, error) {
			return &change, nil
		})
	}
	exec := func(sql string) {
		t.Helper()
		if _, err := store.db.ExecContext(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TRIGGER refuse_move BEFORE INSERT ON archive_quarantine_ledger BEGIN SELECT RAISE(ABORT,'write refused'); END`)
	if err := move(QuarantineRelocation{ID: "older", Digest: sum}); err == nil || !strings.Contains(err.Error(), "record quarantine relocation") {
		t.Fatalf("refused move: %v", err)
	}
	exec(`DROP TRIGGER refuse_move`)
	if err := move(QuarantineRelocation{ID: "older", Digest: sum}); err != nil {
		t.Fatal(err)
	}
	exec(`CREATE TRIGGER refuse_return BEFORE DELETE ON archive_quarantine_ledger BEGIN SELECT RAISE(ABORT,'write refused'); END`)
	if err := move(QuarantineRelocation{ID: "older", Digest: sum, ReturnToVault: true}); err == nil || !strings.Contains(err.Error(), "return to vault") {
		t.Fatalf("refused return: %v", err)
	}
	if err := move(QuarantineRelocation{ID: "older", Digest: sum, DeleteQuarantined: true}); err == nil || !strings.Contains(err.Error(), "quarantine deletion") {
		t.Fatalf("refused deletion: %v", err)
	}
	exec(`DROP TRIGGER refuse_return`)
	exec(`CREATE TRIGGER refuse_retire BEFORE UPDATE ON stage_archive BEGIN SELECT RAISE(ABORT,'write refused'); END`)
	if err := move(QuarantineRelocation{ID: "older", Digest: sum, DeleteQuarantined: true}); err == nil || !strings.Contains(err.Error(), "retire deleted") {
		t.Fatalf("refused retirement: %v", err)
	}
	exec(`DROP TRIGGER refuse_retire`)
	exec(`ALTER TABLE pending_recovery_challenge RENAME TO pending_recovery_challenge_gone`)
	if err := move(QuarantineRelocation{ID: "older", Digest: sum}); err == nil {
		t.Fatal("guard ignored an unreadable snapshot")
	}
	if err := store.CommitQuarantineRelocation(ctx, scope, verifier, "", func(RetentionSnapshot) (*QuarantineRelocation, error) {
		return nil, nil
	}); err == nil {
		t.Fatal("commit ignored an unreadable snapshot")
	}
}
