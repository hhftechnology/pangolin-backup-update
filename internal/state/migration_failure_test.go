package state

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// A schema step that fails partway must roll the whole upgrade back, keep the
// recorded version, and leave the pre-migration copy in place. Rewinding the
// version on a current database replays each step against tables that
// already exist, so every step up to v17 fails on its first statement. The
// v18 and v19 steps are written to be replayable, so they are left out here.
func TestFailedMigrationStepRollsBack(t *testing.T) {
	for version := 1; version < 17; version++ {
		t.Run(fmt.Sprintf("from v%d", version), func(t *testing.T) {
			path := filepath.Join(privateTempDir(t), "state.sqlite")
			s, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.db.ExecContext(t.Context(), fmt.Sprintf("PRAGMA user_version = %d", version)); err != nil {
				t.Fatal(err)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			if reopened, err := Open(path); err == nil {
				_ = reopened.Close()
				t.Fatal("replayed a schema step over existing tables")
			}
			raw, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = raw.Close() }()
			var kept int
			if err := raw.QueryRowContext(t.Context(), "PRAGMA user_version").Scan(&kept); err != nil || kept != version {
				t.Fatalf("failed upgrade changed the version to %d: %v", kept, err)
			}
			info, err := os.Stat(fmt.Sprintf("%s.v%d.bak", path, version))
			if err != nil || info.Mode().Perm() != 0600 {
				t.Fatalf("no private pre-migration copy: %v", err)
			}
		})
	}
}

func TestPreMigrationCopyMustBePrivate(t *testing.T) {
	path := filepath.Join(privateTempDir(t), "state.sqlite")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(t.Context(), "PRAGMA user_version = 17"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path+".v17.bak", 0700); err != nil {
		t.Fatal(err)
	}
	if reopened, err := Open(path); err == nil {
		_ = reopened.Close()
		t.Fatal("migrated over a pre-migration copy that is not a private file")
	}
	if err := os.Remove(path + ".v17.bak"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path+".v17.bak.tmp", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path+".v17.bak.tmp", "keep"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if reopened, err := Open(path); err == nil {
		_ = reopened.Close()
		t.Fatal("migrated without clearing the stale temporary copy")
	}
}

func TestPreMigrationCopyNeedsAWritableDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := privateTempDir(t)
	path := filepath.Join(dir, "state.sqlite")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(t.Context(), "PRAGMA user_version = 17"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0700) })
	if reopened, err := Open(path); err == nil {
		_ = reopened.Close()
		t.Fatal("migrated without a pre-migration copy")
	}
	if _, err := os.Stat(path + ".v17.bak"); !os.IsNotExist(err) {
		t.Fatalf("left a partial copy: %v", err)
	}
}
