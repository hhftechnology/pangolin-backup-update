package controller

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
)

func TestRetentionPreviewNeverReassignsOrDeletes(t *testing.T) {
	opts := StageArchiveOptions{
		ID: "fixture-stage", SQLiteSourceDirectory: filepath.Join(t.TempDir(), "source"),
		StageDirectory: filepath.Join(t.TempDir(), "stage"), VaultDirectory: filepath.Join(t.TempDir(), "vault"),
		RetentionScopeID: "enrolled-source", RetentionKeep: "1",
	}
	key, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	opts.Recipient = key.Recipient().String()
	for _, dir := range []string{opts.StageDirectory, opts.VaultDirectory, opts.SQLiteSourceDirectory} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	h, endpoints := inventoryFixture(t, InventoryOptions{StageArchive: opts})
	db, scope := endpoints.archive.db, endpoints.archive.scope
	rotated := opts
	rotated.RetentionScopeID = "replacement"
	otherScope, _, err := retentionScope(rotated)
	if err != nil || otherScope == scope {
		t.Fatalf("separate source was not isolated: %v", err)
	}
	const stageFile = "older.age"
	vaultFile := filepath.Join(opts.VaultDirectory, stageFile)
	if err := os.WriteFile(vaultFile, []byte("owned fixture copy"), 0600); err != nil {
		t.Fatal(err)
	}
	digest, now := strings.Repeat("a", 64), time.Now()
	for _, row := range []struct{ id, kind string }{
		{"legacy", ""}, {"other", otherScope}, {"older", scope}, {"recent", scope}, {"protected", scope}, {"pending", scope},
	} {
		if err := db.ReserveScopedStageArchive(t.Context(), row.id, now, row.kind); err != nil {
			t.Fatal(err)
		}
		if row.id != "pending" {
			if err := db.FinishStageArchive(t.Context(), row.id, digest, now); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := db.SetStageArchiveProtection(t.Context(), "protected", digest, true); err != nil {
		t.Fatal(err)
	}
	r := inventoryRequest(t, h, http.MethodGet, stageArchivePath, nil, "", true)
	got := assertDecoded[stageArchiveResponse](t, r, http.StatusOK)
	if got.RetentionKeep != 1 || len(got.History) != 6 || strings.Contains(r.Body.String(), scope) || strings.Contains(r.Body.String(), opts.VaultDirectory) {
		t.Fatalf("unexpected or unredacted retention preview: %+v", got)
	}
	holds := map[string]string{"legacy": "unscoped", "other": "unscoped", "older": "needs-recovery-proof",
		"recent": "needs-recovery-proof", "protected": "protected", "pending": "unconfirmed"}
	for _, row := range got.History {
		if row.Retention != holds[row.ID] {
			t.Errorf("unexpected hold for %s: %q", row.ID, row.Retention)
		}
	}
	if err := db.SetStageArchiveProtection(t.Context(), "protected", digest, false); err != nil {
		t.Fatal(err)
	}
	got = assertDecoded[stageArchiveResponse](t, inventoryRequest(t, h, http.MethodGet, stageArchivePath, nil, "", true), http.StatusOK)
	if got.History[1].Retention != "recent" {
		t.Fatalf("newest sealed copy not held: %+v", got.History)
	}
	if body, err := os.ReadFile(vaultFile); err != nil || string(body) != "owned fixture copy" {
		t.Fatalf("retention preview changed a vault file: %v", err)
	}
}
