//go:build linux

package controller

import (
	"database/sql"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filippo.io/age"
	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
)

func TestControllerCapturesLivePangolinSQLite(t *testing.T) {
	root := filepath.Join(t.TempDir(), "source")
	stages, vault := t.TempDir(), t.TempDir()
	for _, path := range []string{stages, vault, filepath.Join(root, "config", "db")} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	relative := filepath.Join("config", "db", "db.sqlite")
	writer, err := sql.Open("sqlite", filepath.Join(root, relative))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := writer.Close(); err != nil {
			t.Error(err)
		}
	})
	writer.SetMaxOpenConns(1)
	if _, err := writer.ExecContext(t.Context(), `PRAGMA journal_mode=WAL;
		PRAGMA wal_autocheckpoint=0; CREATE TABLE observed (value TEXT);
		INSERT INTO observed VALUES ('last committed')`); err != nil {
		t.Fatal(err)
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
	if _, err := tx.ExecContext(t.Context(), "INSERT INTO observed VALUES ('still uncommitted')"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "compose.yml"), []byte("not part of this backup"), 0600); err != nil {
		t.Fatal(err)
	}
	key, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	opts := StageArchiveOptions{
		ID: "sqlite-capture", StageDirectory: stages, VaultDirectory: vault,
		SQLiteSourceDirectory: root, Recipient: key.Recipient().String(),
	}
	if !validArchiveDirectories(opts) {
		t.Fatal("independent capture directories rejected")
	}
	bad := opts
	bad.SQLiteSourceDirectory = filepath.Dir(stages)
	if validArchiveDirectories(bad) {
		t.Fatal("overlapping capture directories accepted")
	}
	h, _ := inventoryFixture(t, InventoryOptions{StageArchive: opts})
	r := inventoryRequest(t, h, http.MethodPost, stageArchivePath, nil, inventoryOrigin, true)
	status := assertDecoded[stageArchiveResponse](t, r, http.StatusOK)
	if status.Source != "pangolin-sqlite" || status.Attempt == nil || status.Attempt.Status != "sealed" || strings.Contains(r.Body.String(), root) {
		t.Fatalf("unexpected capture response: %+v", status)
	}
	entries, err := os.ReadDir(stages)
	if err != nil || len(entries) != 0 {
		t.Fatalf("temporary plaintext not removed: %v", err)
	}
	f, err := os.Open(filepath.Join(vault, "sqlite-capture.age"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := f.Close(); err != nil {
			t.Error(err)
		}
	}()
	dest := filepath.Join(t.TempDir(), "restored")
	if _, err := backup.RestoreEncrypted(f, dest, backup.DefaultLimits(), key.String()); err != nil {
		t.Fatal(err)
	}
	entries, err = os.ReadDir(dest)
	if err != nil || len(entries) != 1 || entries[0].Name() != "config" {
		t.Fatalf("archive included unexpected files: %v", err)
	}
	restored, err := sql.Open("sqlite", filepath.Join(dest, relative))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := restored.Close(); err != nil {
			t.Error(err)
		}
	}()
	var value string
	if err := restored.QueryRowContext(t.Context(), "SELECT group_concat(value) FROM observed").Scan(&value); err != nil || value != "last committed" {
		t.Fatalf("restored wrong transaction boundary: %q %v", value, err)
	}
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, stageArchivePath, nil, inventoryOrigin, true), http.StatusConflict)
}
