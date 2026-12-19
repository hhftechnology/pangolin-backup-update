//go:build linux

package backup

import (
	"bytes"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"filippo.io/age"
)

func fixturePangolinSQLite(t *testing.T) (string, *sql.DB) {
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
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	db.SetMaxOpenConns(1)
	_, err = db.ExecContext(t.Context(), `
	 PRAGMA journal_mode = WAL;
	 PRAGMA wal_autocheckpoint = 0;
	 CREATE TABLE fixture_routes (name TEXT NOT NULL UNIQUE);
	 INSERT INTO fixture_routes VALUES ('committed in WAL');
	`)
	if err != nil {
		t.Fatal(err)
	}
	return root, db
}

func requireCapturedRoute(t *testing.T, root string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(pangolinSQLiteRelative))
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("snapshot not private: %v; %v", info, err)
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Stat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected snapshot sidecar: %s: %v", suffix, err)
		}
	}
	db, err := sql.Open("sqlite", sqliteSnapshotURI(path, "ro"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	rows, err := db.QueryContext(t.Context(), "SELECT name FROM fixture_routes")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			t.Error(err)
		}
	}()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil || !reflect.DeepEqual(names, []string{"committed in WAL"}) {
		t.Fatalf("snapshot contents: %v; %v", names, err)
	}
}

func TestPangolinSQLiteCaptureDuringWriteThenRecover(t *testing.T) {
	root, writer := fixturePangolinSQLite(t)
	wal, err := os.Stat(filepath.Join(root, filepath.FromSlash(pangolinSQLiteRelative)) + "-wal")
	if err != nil || wal.Size() < 4096 {
		t.Fatalf("fixture has no active WAL: %v", err)
	}
	tx, err := writer.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := tx.Rollback(); err != nil {
			t.Error(err)
		}
	}()
	if _, err := tx.ExecContext(t.Context(), "INSERT INTO fixture_routes VALUES ('uncommitted')"); err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(t.TempDir(), "private")
	if err := os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(parent, "fresh-stage")
	if err := StagePangolinSQLite(t.Context(), root, stage); err != nil {
		t.Fatal(err)
	}
	requireCapturedRoute(t, stage)
	if err := StagePangolinSQLite(t.Context(), root, stage); err == nil {
		t.Fatal("stage was overwritten")
	}
	key, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	var ciphertext bytes.Buffer
	if _, err := CreateEncrypted(&ciphertext, stage, DefaultLimits(), key.Recipient().String()); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(parent, "new-restore")
	if _, err := RestoreEncrypted(&ciphertext, dest, DefaultLimits(), key.String()); err != nil {
		t.Fatal(err)
	}
	requireCapturedRoute(t, dest)

	var value string
	if err := tx.QueryRowContext(t.Context(), "SELECT name FROM fixture_routes WHERE name='uncommitted'").Scan(&value); err != nil || value != "uncommitted" {
		t.Fatalf("source writer transaction changed: %q; %v", value, err)
	}
}

func TestPangolinSQLiteStageRejectsSymlinkAndNestedDestination(t *testing.T) {
	root, _ := fixturePangolinSQLite(t)
	inside := filepath.Join(root, "private")
	if err := os.Mkdir(inside, 0700); err != nil {
		t.Fatal(err)
	}
	if err := StagePangolinSQLite(t.Context(), root, filepath.Join(inside, "no")); err == nil {
		t.Fatal("snapshot allowed within the source")
	}
	parent := filepath.Join(t.TempDir(), "private")
	if err := os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(parent, "source-link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(parent, "no")
	if err := StagePangolinSQLite(t.Context(), link, destination); err == nil {
		t.Fatal("symlink source accepted")
	}
	if _, err := os.Stat(destination); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("failed capture left an output")
	}
}
