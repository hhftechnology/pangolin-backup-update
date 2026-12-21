//go:build linux

package backup

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// rollbackJournalSource makes a Pangolin SQLite file that uses a rollback
// journal, so a writer's exclusive lock blocks the snapshot reader.
func rollbackJournalSource(t *testing.T) (string, *sql.DB) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "compose")
	file := filepath.Join(root, filepath.FromSlash(pangolinSQLiteRelative))
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", sqliteSnapshotURI(file, "rwc"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.ExecContext(t.Context(), `
	 PRAGMA journal_mode = DELETE;
	 CREATE TABLE fixture_routes (name TEXT NOT NULL UNIQUE);
	 INSERT INTO fixture_routes VALUES ('committed in WAL');
	`); err != nil {
		t.Fatal(err)
	}
	return root, db
}

func privateParent(t *testing.T) string {
	t.Helper()
	parent := filepath.Join(t.TempDir(), "private")
	if err := os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	return parent
}

func holdExclusive(t *testing.T, db *sql.DB) *sql.Conn {
	t.Helper()
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(t.Context(), "BEGIN EXCLUSIVE; INSERT INTO fixture_routes VALUES ('uncommitted')"); err != nil {
		t.Fatal(err)
	}
	return conn
}

func TestPangolinSQLiteSnapshotRetriesWhileLocked(t *testing.T) {
	root, db := rollbackJournalSource(t)
	conn := holdExclusive(t, db)
	released := make(chan struct{})
	go func() {
		time.Sleep(300 * time.Millisecond)
		_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		_ = conn.Close()
		close(released)
	}()
	dest := filepath.Join(privateParent(t), "snapshot")
	if err := StagePangolinSQLite(t.Context(), root, dest); err != nil {
		t.Fatalf("snapshot after the lock cleared: %v", err)
	}
	<-released
	requireCapturedRoute(t, dest)
}

func TestPangolinSQLiteSnapshotGivesUpWhenCancelled(t *testing.T) {
	root, db := rollbackJournalSource(t)
	conn := holdExclusive(t, db)
	defer func() {
		_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		_ = conn.Close()
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 600*time.Millisecond)
	defer cancel()
	dest := filepath.Join(privateParent(t), "snapshot")
	if err := StagePangolinSQLite(ctx, root, dest); err == nil {
		t.Fatal("snapshot succeeded while the database stayed locked")
	}
	if _, err := os.Stat(dest); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("failed snapshot left an output")
	}
}

func TestIsSQLiteBusy(t *testing.T) {
	for err, want := range map[error]bool{
		nil:                                  false,
		errors.New("database is locked (5)"): true,
		errors.New("step: SQLITE_BUSY"):      true,
		errors.New("disk I/O error"):         false,
		context.DeadlineExceeded:             false,
	} {
		if got := isSQLiteBusy(err); got != want {
			t.Fatalf("isSQLiteBusy(%v) = %t", err, got)
		}
	}
}

func TestPangolinSQLiteSourceChecks(t *testing.T) {
	root, _ := fixturePangolinSQLite(t)
	file := filepath.Join(root, filepath.FromSlash(pangolinSQLiteRelative))
	if err := validateSQLiteSource(file); err != nil {
		t.Fatalf("valid WAL source: %v", err)
	}
	if err := validateSQLiteSourceWithLimit(file, 10); err == nil {
		t.Fatal("source larger than the limit accepted")
	}
	if err := os.Rename(file+"-shm", file+"-shm.moved"); err != nil {
		t.Fatal(err)
	}
	if err := validateSQLiteSource(file); err == nil || !strings.Contains(err.Error(), "sidecars") {
		t.Fatalf("WAL source without SHM: %v", err)
	}
	if err := os.Symlink(file+"-shm.moved", file+"-shm"); err != nil {
		t.Fatal(err)
	}
	if err := validateSQLiteSource(file); err == nil {
		t.Fatal("symlinked sidecar accepted")
	}

	dir := filepath.Join(t.TempDir(), "db")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	notSQLite := filepath.Join(dir, "db.sqlite")
	if err := os.WriteFile(notSQLite, []byte(strings.Repeat("x", 200)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := validateSQLiteSource(notSQLite); err == nil || !strings.Contains(err.Error(), "ordinary SQLite") {
		t.Fatalf("non-SQLite file: %v", err)
	}
	tiny := filepath.Join(dir, "tiny.sqlite")
	if err := os.WriteFile(tiny, []byte("SQLite format 3\x00"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := validateSQLiteSource(tiny); err == nil {
		t.Fatal("truncated database accepted")
	}
	if err := validateSQLiteSource(filepath.Join(dir, "missing.sqlite")); err == nil {
		t.Fatal("missing database accepted")
	}
}

func TestStagePangolinSQLiteRejectsBadDestinations(t *testing.T) {
	root, _ := fixturePangolinSQLite(t)
	parent := privateParent(t)
	if err := StagePangolinSQLite(t.Context(), root, "relative/snapshot"); err == nil {
		t.Fatal("relative destination accepted")
	}
	if err := StagePangolinSQLite(t.Context(), root, parent+"/./snapshot"); err == nil {
		t.Fatal("unnormalized destination accepted")
	}
	shared := filepath.Join(t.TempDir(), "shared")
	if err := os.Mkdir(shared, 0755); err != nil {
		t.Fatal(err)
	}
	if err := StagePangolinSQLite(t.Context(), root, filepath.Join(shared, "snapshot")); err == nil {
		t.Fatal("shared parent accepted")
	}
	existing := filepath.Join(parent, "existing")
	if err := os.Mkdir(existing, 0700); err != nil {
		t.Fatal(err)
	}
	if err := StagePangolinSQLite(t.Context(), root, existing); err == nil {
		t.Fatal("existing destination replaced")
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := StagePangolinSQLite(cancelled, root, filepath.Join(parent, "snapshot")); err == nil {
		t.Fatal("cancelled capture ran")
	}
	if err := StagePangolinSQLiteWithLimit(t.Context(), root, filepath.Join(parent, "small"), 50); err == nil {
		t.Fatal("source over the byte limit captured")
	}
}
