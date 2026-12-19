package state

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestHostStackPathIsSavedAndMigrated(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(privateTempDir(t), "state.sqlite")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := s.PutHost(ctx, stateHostFixture())
	if err != nil || saved.StackPath != "" {
		t.Fatalf("default host: %+v %v", saved, err)
	}
	saved.StackPath = "/srv/pangolin"
	updated, err := s.PutHost(ctx, saved)
	if err != nil || updated.Revision != saved.Revision+1 {
		t.Fatalf("path edit: %+v %v", updated, err)
	}
	if got, err := s.Host(ctx, saved.ID); err != nil || got.StackPath != "/srv/pangolin" {
		t.Fatalf("read back %+v %v", got, err)
	}
	bad := updated
	bad.StackPath = "relative/path"
	if _, err := s.PutHost(ctx, bad); err == nil || errors.Is(err, ErrInventoryRevision) {
		t.Fatalf("relative path accepted: %v", err)
	}
	// A v18 database gains the column, and existing hosts keep the default.
	if _, err := s.db.ExecContext(ctx, "ALTER TABLE hosts DROP COLUMN stack_path; PRAGMA user_version = 18"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openTestStore(t, path)
	if got, err := s.Host(ctx, saved.ID); err != nil || got.StackPath != "" || got.Name != saved.Name {
		t.Fatalf("migrated host %+v %v", got, err)
	}
}

func TestRehearsalIdentityCoversTheStackFolder(t *testing.T) {
	src, dst := stateHostFixture(), stateHostFixture()
	src.ID, dst.ID, dst.Name, dst.IP = 1, 2, "Destination", "9.9.9.9"
	before, err := ComputeRehearsalIdentityV1(src, dst, nil, RehearsalSelection{})
	if err != nil {
		t.Fatal(err)
	}
	src.StackPath = "/srv/pangolin"
	after, err := ComputeRehearsalIdentityV1(src, dst, nil, RehearsalSelection{})
	if err != nil || before == after {
		t.Fatal("a new stack folder kept the reviewed identity")
	}
}
