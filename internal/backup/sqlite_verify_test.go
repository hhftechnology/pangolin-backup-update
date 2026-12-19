package backup

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sqliteWithFreePages(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	if _, err := db.ExecContext(t.Context(), `CREATE TABLE filler (body TEXT)`); err != nil {
		t.Fatal(err)
	}
	for range 200 {
		if _, err := db.ExecContext(t.Context(), `INSERT INTO filler VALUES (?)`, strings.Repeat("x", 4000)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(t.Context(), `DELETE FROM filler`); err != nil {
		t.Fatal(err)
	}
}

// A staged snapshot is compacted when it carries many free pages, and is
// refused when it is not a clean standalone SQLite file.
func TestVerifyStandaloneSQLite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "db.sqlite")
	sqliteWithFreePages(t, path)
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyStandaloneSQLite(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(path)
	if err != nil || after.Size() >= before.Size() || after.Mode().Perm() != 0600 {
		t.Fatalf("snapshot was not compacted privately: %d -> %d bytes, %v", before.Size(), after.Size(), err)
	}
	if _, err := os.Stat(path + ".compact"); !os.IsNotExist(err) {
		t.Fatal("left the compacted copy behind")
	}

	garbage := filepath.Join(dir, "garbage.sqlite")
	if err := os.WriteFile(garbage, []byte(strings.Repeat("not a database ", 400)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := verifyStandaloneSQLite(t.Context(), garbage); err == nil {
		t.Fatal("accepted a file that is not SQLite")
	}

	sidecar := filepath.Join(dir, "sidecar.sqlite")
	sqliteWithFreePages(t, sidecar)
	if err := os.WriteFile(sidecar+"-shm", []byte("stale"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := verifyStandaloneSQLite(t.Context(), sidecar); err == nil || !strings.Contains(err.Error(), "sidecar") {
		t.Fatalf("accepted a snapshot with a leftover sidecar: %v", err)
	}
}
