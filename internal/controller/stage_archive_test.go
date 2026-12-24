package controller

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
)

const stageArchivePath = "/staged-archive"

func TestStageArchiveSealsAndRecoversFixture(t *testing.T) {
	source := filepath.Join(t.TempDir(), "stage")
	vault := filepath.Join(t.TempDir(), "vault")
	for _, dir := range []string{source, vault} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	const content = "verified fixture contents"
	if err := os.WriteFile(filepath.Join(source, "marker"), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	key, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	h, _ := inventoryFixture(t, InventoryOptions{StageArchive: StageArchiveOptions{
		ID: "fixture-01", StageDirectory: source, VaultDirectory: vault, Recipient: key.Recipient().String(),
	}})
	assertStatus(t, inventoryRequest(t, h, http.MethodGet, stageArchivePath, nil, "", false), http.StatusUnauthorized)
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, stageArchivePath, nil, "https://other.example.test", true), http.StatusForbidden)
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, stageArchivePath, map[string]string{"path": "/var/lib"}, inventoryOrigin, true), http.StatusBadRequest)
	before := assertDecoded[stageArchiveResponse](t, inventoryRequest(t, h, http.MethodGet, stageArchivePath, nil, "", true), http.StatusOK)
	if !before.Enabled || before.Attempt != nil {
		t.Fatalf("bad initial status: %+v", before)
	}
	r := inventoryRequest(t, h, http.MethodPost, stageArchivePath, nil, inventoryOrigin, true)
	made := assertDecoded[stageArchiveResponse](t, r, http.StatusOK)
	if made.Attempt == nil || made.Attempt.Status != "sealed" || made.Attempt.FinishedAt == nil ||
		strings.Contains(r.Body.String(), key.Recipient().String()) || strings.Contains(r.Body.String(), vault) {
		t.Fatalf("bad completion status: %+v", made)
	}
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, stageArchivePath, nil, inventoryOrigin, true), http.StatusConflict)
	assertStatus(t, inventoryRequest(t, h, http.MethodGet, "/activity", nil, "", false), http.StatusUnauthorized)
	activity := inventoryRequest(t, h, http.MethodGet, "/activity", nil, "", true)
	if activity.Code != http.StatusOK || strings.Count(activity.Body.String(), "backup_sealed") != 1 ||
		strings.Contains(activity.Body.String(), "fixture-01") || strings.Contains(activity.Body.String(), vault) ||
		strings.Contains(activity.Body.String(), key.Recipient().String()) || strings.Contains(activity.Body.String(), made.Attempt.CiphertextSHA256) {
		t.Fatalf("unexpected redacted completion notice: %s", activity.Body.String())
	}

	path := filepath.Join(vault, "fixture-01.age")
	ciphertext, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(ciphertext)
	if made.Attempt.CiphertextSHA256 != hex.EncodeToString(digest[:]) {
		t.Fatal("recorded digest does not identify the encrypted archive")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := f.Close(); err != nil {
			t.Error(err)
		}
	})
	wrongKey, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := backup.VerifyEncrypted(f, backup.DefaultLimits(), wrongKey.String()); err == nil {
		t.Fatal("wrong off-host identity accepted")
	}
	if _, err := f.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := backup.VerifyEncrypted(f, backup.DefaultLimits(), key.String()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "new-restore")
	if _, err := backup.RestoreEncrypted(f, dest, backup.DefaultLimits(), key.String()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dest, "marker"))
	if err != nil || string(data) != content {
		t.Fatal("independent restore did not recover exact contents")
	}
}

func TestStageArchiveLeavesExistingArtifactUntouched(t *testing.T) {
	source, vault := t.TempDir(), t.TempDir()
	for _, dir := range []string{source, vault} {
		if err := os.Chmod(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if validArchiveDirectories(StageArchiveOptions{StageDirectory: source, VaultDirectory: filepath.Join(source, "vault")}) ||
		validArchiveDirectories(StageArchiveOptions{StageDirectory: vault, VaultDirectory: vault}) {
		t.Fatal("nested or identical stage and vault accepted")
	}
	if err := os.WriteFile(filepath.Join(source, "marker"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	const marker = "existing-file"
	target := filepath.Join(vault, "collision.age")
	if err := os.WriteFile(target, []byte(marker), 0600); err != nil {
		t.Fatal(err)
	}
	key, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	h, _ := inventoryFixture(t, InventoryOptions{StageArchive: StageArchiveOptions{
		ID: "collision", StageDirectory: source, VaultDirectory: vault, Recipient: key.Recipient().String(),
	}})
	failed := inventoryRequest(t, h, http.MethodPost, stageArchivePath, nil, inventoryOrigin, true)
	if failed.Code != http.StatusBadGateway || !strings.Contains(failed.Body.String(), `"reason":"seal"`) || strings.Contains(failed.Body.String(), vault) {
		t.Fatalf("a failed capture did not report its reason: %d %s", failed.Code, failed.Body.String())
	}
	made := assertDecoded[stageArchiveResponse](t, inventoryRequest(t, h, http.MethodGet, stageArchivePath, nil, "", true), http.StatusOK)
	if made.Attempt == nil || made.Attempt.Status != "unconfirmed" || made.Attempt.Failure != "seal" {
		t.Fatalf("an occupied destination was marked sealed: %+v", made)
	}
	activity := inventoryRequest(t, h, http.MethodGet, "/activity", nil, "", true)
	if activity.Code != http.StatusOK || strings.Count(activity.Body.String(), "backup_unconfirmed") != 1 || !strings.Contains(activity.Body.String(), `"subject":"seal"`) ||
		strings.Contains(activity.Body.String(), "collision") || strings.Contains(activity.Body.String(), vault) {
		t.Fatalf("unexpected redacted unconfirmed notice: %s", activity.Body.String())
	}

	data, err := os.ReadFile(target)
	if err != nil || string(data) != marker {
		t.Fatal("archive at occupied destination was changed")
	}
}

func TestStageArchiveHistoryOutlivesActiveConfiguration(t *testing.T) {
	h, endpoints := inventoryFixture(t, InventoryOptions{})
	db := endpoints.archive.db
	now := time.Now()
	for i := 0; i < 32; i++ {
		id := fmt.Sprintf("prior-%02d", i)
		if err := db.ReserveStageArchive(t.Context(), id, now); err != nil {
			t.Fatal(err)
		}
		if i == 30 {
			if err := db.FinishStageArchive(t.Context(), id, strings.Repeat("a", 64), now.Add(time.Second)); err != nil {
				t.Fatal(err)
			}
		}
	}
	assertStatus(t, inventoryRequest(t, h, http.MethodGet, stageArchivePath, nil, "", false), http.StatusUnauthorized)
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, stageArchivePath, nil, inventoryOrigin, true), http.StatusNotFound)
	got := assertDecoded[stageArchiveResponse](t, inventoryRequest(t, h, http.MethodGet, stageArchivePath, nil, "", true), http.StatusOK)
	if got.Enabled || got.Attempt != nil || len(got.History) != 30 {
		t.Fatalf("unexpected disabled controller history: %+v", got)
	}
	if got.History[0].ID != "prior-31" || got.History[0].Status != "reserved" ||
		got.History[1].ID != "prior-30" || got.History[1].Status != "sealed" ||
		got.History[29].ID != "prior-02" {
		t.Fatalf("wrong history order or states: %+v", got.History)
	}
}
