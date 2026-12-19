package state

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestV18MigrationKeepsAuditHistory(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "state.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if err := s.RecordAudit(ctx, "backup_sealed", "manual", time.Unix(1797500000, 0)); err != nil {
		t.Fatal(err)
	}
	// Rebuild the v17 table shape, whose CHECK list lacks the new actions.
	v17 := strings.ReplaceAll(stateV18Schema, "audit_history_v17", "audit_history_v18")
	v17 = strings.Replace(v17, ",\n   'pangolin_upgrade_started','pangolin_upgrade_finished','migration_started','migration_finished',\n   'host_prerequisites_missing'", "", 1)
	v17 = strings.Replace(v17, "PRAGMA user_version = 18", "PRAGMA user_version = 17", 1)
	if _, err := s.db.ExecContext(ctx, v17); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, "INSERT INTO audit_history (occurred_at, action, subject) VALUES ('2026-12-19T00:00:00Z', 'migration_started', '')"); err == nil {
		t.Fatal("the v17 fixture accepted a v18 action")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	var version int
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version != schemaVersion {
		t.Fatalf("version %d, %v", version, err)
	}
	for _, action := range []string{"pangolin_upgrade_started", "pangolin_upgrade_finished", "migration_started", "migration_finished", "host_prerequisites_missing"} {
		if err := s.RecordAudit(ctx, action, "fixture", time.Now()); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
	}
	var subject string
	if err := s.db.QueryRowContext(ctx, "SELECT subject FROM audit_history WHERE action = 'backup_sealed'").Scan(&subject); err != nil || subject != "manual" {
		t.Fatalf("lost the existing audit row: %q %v", subject, err)
	}
	for _, action := range []string{"pangolin_upgrade_finished", "migration_started", "migration_finished", "host_prerequisites_missing"} {
		if !webhookNotifyActions[action] {
			t.Errorf("%s does not notify", action)
		}
	}
	if webhookNotifyActions["pangolin_upgrade_started"] {
		t.Error("a started upgrade should not page the operator")
	}
}
