package state

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInspectOfflineRefusals(t *testing.T) {
	if err := InspectOffline(t.Context(), ""); err == nil {
		t.Error("inspected an empty path")
	}
	if err := InspectOffline(t.Context(), ":memory:"); err == nil {
		t.Error("inspected an in-memory database")
	}
	dir := privateTempDir(t)
	if err := InspectOffline(t.Context(), dir+string(filepath.Separator)); err == nil {
		t.Error("inspected a directory path")
	}

	shared := filepath.Join(dir, "shared.sqlite")
	if err := os.WriteFile(shared, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := InspectOffline(t.Context(), shared); err == nil || !strings.Contains(err.Error(), "not private") {
		t.Errorf("inspected a readable state file: %v", err)
	}

	foreign := filepath.Join(dir, "foreign.sqlite")
	db, err := sql.Open("sqlite", foreign)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), "CREATE TABLE other (x INTEGER)"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(foreign, 0600); err != nil {
		t.Fatal(err)
	}
	if err := InspectOffline(t.Context(), foreign); !errors.Is(err, ErrIncompatibleSchema) {
		t.Errorf("inspected another application's database: %v", err)
	}

	garbage := filepath.Join(dir, "garbage.sqlite")
	if err := os.WriteFile(garbage, []byte(strings.Repeat("not sqlite ", 500)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := InspectOffline(t.Context(), garbage); err == nil {
		t.Error("inspected a file that is not SQLite")
	}

	current := filepath.Join(dir, "current.sqlite")
	s := openTestStore(t, current)
	if _, err := s.db.ExecContext(t.Context(), "DELETE FROM settings"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := InspectOffline(t.Context(), current); err == nil || !strings.Contains(err.Error(), "settings") {
		t.Errorf("inspected state without its settings row: %v", err)
	}
}
