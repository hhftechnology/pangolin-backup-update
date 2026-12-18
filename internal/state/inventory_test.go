package state

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestInventoryMigratesVersionOneWithSettingsAndHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private", "controller.sqlite")
	dsn, err := preparePath(path)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(t.Context(), `
  CREATE TABLE settings (id INTEGER PRIMARY KEY,project TEXT NOT NULL,backup_directory TEXT NOT NULL) STRICT;
  INSERT INTO settings VALUES (1,'migrate-project','/saved');
  CREATE TABLE audit_history (id INTEGER PRIMARY KEY AUTOINCREMENT, occurred_at TEXT NOT NULL, action TEXT NOT NULL CHECK(action='settings_updated')) STRICT;
  INSERT INTO audit_history VALUES (11,'2026-12-17T00:00:00Z','settings_updated');
  PRAGMA application_id = 1346454101;
  PRAGMA user_version = 1;
 `)
	if err := errors.Join(err, db.Close()); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	}()
	got, err := s.Get(t.Context())
	if err != nil || got != (Settings{Project: "migrate-project", BackupDirectory: "/saved"}) {
		t.Fatalf("lost settings: %+v %v", got, err)
	}
	if _, err := s.PutHost(t.Context(), stateHostFixture()); err != nil {
		t.Fatal(err)
	}
	entries, err := s.History(t.Context(), 10)
	if err != nil || len(entries) != 2 || entries[1].ID != 11 || entries[0].ID <= 11 || entries[0].Action != "host_added" {
		t.Fatalf("lost history: %+v %v", entries, err)
	}
	var version int
	if err := s.db.QueryRowContext(t.Context(), "PRAGMA user_version").Scan(&version); err != nil || version != schemaVersion {
		t.Fatalf("migration version %d: %v", version, err)
	}
}

func TestInventoryNoOpAuditAndPersistentRelations(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private", "controller.sqlite")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	defer func() {
		if !closed {
			if err := s.Close(); err != nil {
				t.Error(err)
			}
		}
	}()
	h, err := s.PutHost(t.Context(), stateHostFixture())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutHost(t.Context(), h); err != nil {
		t.Fatal(err)
	}
	d, err := s.PutDomain(t.Context(), Domain{Name: "example.org", Provider: "manual", HostID: h.ID, RecordType: "A", ExpectedIP: "8.8.8.8"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutDomain(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	history, err := s.History(t.Context(), 10)
	if err != nil || len(history) != 2 {
		t.Fatalf("no-op writes left extra events: %+v %v", history, err)
	}
	if _, err := s.db.ExecContext(t.Context(), "DELETE FROM hosts WHERE id=?", h.ID); err == nil {
		t.Fatal("foreign key did not guard direct host deletion")
	}
	if err := s.DeleteHost(t.Context(), h.ID); !errors.Is(err, ErrInventoryInUse) {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	closed = true
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	closed = false
	host, err := s.Host(t.Context(), h.ID)
	if err != nil || host != h {
		t.Fatalf("host was not persisted: %+v %v", host, err)
	}
	domain, err := s.Domain(t.Context(), d.ID)
	if err != nil || domain != d {
		t.Fatalf("domain was not persisted: %+v %v", domain, err)
	}
}

func stateHostFixture() Host {
	return Host{Name: "Migration fixture", Role: "either", IP: "8.8.8.8", SSHPort: 22, SSHUser: "pabu",
		HostKeyFingerprint: "SHA256:" + strings.Repeat("A", 43)}
}

func TestRehearsalSchemaMigrationPreservesV2Inventory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private", "controller.sqlite")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	before, err := s.PutHost(t.Context(), stateHostFixture())
	if err != nil {
		if closeErr := s.Close(); closeErr != nil {
			t.Error(closeErr)
		}
		t.Fatal(err)
	}
	_, err = s.db.ExecContext(t.Context(), v17DowngradeSQL+"DROP TABLE scheduled_archive_replicas; DROP TABLE archive_quarantine_ledger; DROP TABLE pending_recovery_challenge; DROP TABLE latest_recovery_receipt; DROP TABLE stage_archive_protection; DROP TABLE stage_archive; DROP TABLE rehearsal_draft; DROP TABLE automatic_update; DROP TABLE schedule_pause; DROP TABLE webhook_cursor; PRAGMA user_version = 2")
	if err := errors.Join(err, s.Close()); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	got, err := s.Host(t.Context(), before.ID)
	if err != nil || got != before {
		t.Fatalf("host inventory changed after upgrade: %+v, %v", got, err)
	}
	draft, err := s.Rehearsal(t.Context())
	if err != nil || draft != nil {
		t.Fatalf("unexpected draft after upgrade: %+v, %v", draft, err)
	}
}
