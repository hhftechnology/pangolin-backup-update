package state

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestQuarantineLedgerMigratesAndDoesNotInventPastMoves(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(privateTempDir(t), "quarantine.sqlite")
	prior := openTestStore(t, path)
	at := time.Unix(1797500000, 0)
	scope, sum, verifier := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	if err := prior.ReserveScopedStageArchive(ctx, "older", at, scope); err != nil {
		t.Fatal(err)
	}
	if err := prior.FinishStageArchive(ctx, "older", sum, at); err != nil {
		t.Fatal(err)
	}
	if _, err := prior.db.ExecContext(ctx, v17DowngradeSQL+"DROP TABLE scheduled_archive_replicas; DROP TABLE archive_quarantine_ledger; PRAGMA user_version=14"); err != nil {
		t.Fatal(err)
	}
	store := openTestStore(t, path)
	row := func(s *Store) StageArchiveEntry {
		t.Helper()
		rows, err := s.StageArchiveHistory(ctx)
		if err != nil || len(rows) != 1 {
			t.Fatalf("bad migrated history: %+v %v", rows, err)
		}
		return rows[0]
	}
	if got := row(store); got.QuarantinedAt != nil || got.CiphertextSHA256 != sum {
		t.Fatal("migration guessed provenance or lost the archive")
	}
	failed := errors.New("fixture move did not sync")
	moved := at.Add(time.Hour)
	if err := store.WithQuarantineRelocation(ctx, scope, verifier, func(RetentionSnapshot) (*QuarantineRelocation, error) {
		return &QuarantineRelocation{ID: "older", Digest: sum, MovedAt: moved}, failed
	}); !errors.Is(err, failed) || row(store).QuarantinedAt != nil {
		t.Fatal("recorded a move that did not complete")
	}
	if err := store.WithQuarantineRelocation(ctx, scope, verifier, func(RetentionSnapshot) (*QuarantineRelocation, error) {
		return &QuarantineRelocation{ID: "older", Digest: sum, MovedAt: moved}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := row(openTestStore(t, path)); got.QuarantinedAt == nil || !got.QuarantinedAt.Equal(moved) {
		t.Fatal("recorded move did not survive reopen")
	}
}
