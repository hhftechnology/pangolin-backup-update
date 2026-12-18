package controller

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/rescuestage"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

type readinessHistory struct {
	stageArchiveStore
	rows []state.StageArchiveEntry
}

func (r *readinessHistory) StageArchiveHistory(context.Context) ([]state.StageArchiveEntry, error) {
	return r.rows, nil
}

func TestReadinessHoldsMissingForeignAndQuarantinedBackups(t *testing.T) {
	t.Parallel()
	db := &readinessHistory{}
	now := time.Now().Add(-time.Minute)
	scope := strings.Repeat("1", 64)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	vault, mailbox := filepath.Join(root, "vault"), filepath.Join(root, "mailbox")
	for _, dir := range []string{vault, mailbox} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	a := &stagedArchiveEndpoints{config: StageArchiveOptions{VaultDirectory: vault, RescueMailbox: mailbox}, db: db, scope: scope}
	h := &settingsEndpoints{inventory: &inventoryEndpoints{archive: a}}
	read := func() map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		h.healthStatus(w, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
		var result map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &result); w.Code != http.StatusOK || err != nil {
			t.Fatalf("read readiness: %d %v", w.Code, err)
		}
		return result
	}
	record := func(id, enrollment string) {
		t.Helper()
		db.rows = append([]state.StageArchiveEntry{{
			ID: id, RetentionScope: enrollment, StageArchive: state.StageArchive{Status: "sealed", FinishedAt: &now},
		}}, db.rows...)
	}
	write := func(path string) {
		t.Helper()
		if err := os.WriteFile(path, []byte("sealed fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}

	record("healthy-copy", scope)
	record("foreign", strings.Repeat("2", 64))
	record("quarantined", scope)
	record("missing", scope)
	write(filepath.Join(vault, "healthy-copy.age"))
	write(filepath.Join(vault, "foreign.age"))
	write(filepath.Join(vault, "quarantined.age"))
	quarantine := filepath.Join(vault, quarantineDir)
	if err := os.Mkdir(quarantine, 0700); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(quarantine, "quarantined.age"))
	if err := rescuestage.WriteHeartbeat(mailbox, "without-crowdsec", now); err != nil {
		t.Fatal(err)
	}
	first := read()
	archive, ok := first["newestSealed"].(map[string]any)
	if !ok || archive["id"] != "healthy-copy" || first["vaultReachable"] != true || first["vaultWritable"] != nil {
		t.Fatalf("unexpected readiness fields: %+v", first)
	}
	if worker := first["rescueWorker"].(map[string]any); worker["healthy"] != false {
		t.Fatalf("mismatched profile shown as healthy: %+v", worker)
	}
	if err := rescuestage.WriteHeartbeat(mailbox, "with-crowdsec", now); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(vault, "healthy-copy.age")); err != nil {
		t.Fatal(err)
	}
	second := read()
	if second["newestSealed"] != nil {
		t.Fatalf("unavailable archives appeared in readiness: %+v", second)
	}
	if worker := second["rescueWorker"].(map[string]any); worker["healthy"] != true {
		t.Fatalf("matching fresh profile not shown: %+v", worker)
	}
}
