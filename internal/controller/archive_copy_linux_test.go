//go:build linux

package controller

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"filippo.io/age"

	"golang.org/x/sys/unix"
)

func TestVaultCopyRequiresExactRegularBytes(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "vault")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	const file = "checked.age"
	path := filepath.Join(dir, file)
	body := []byte("encrypted bytes fixture")
	d := sha256.Sum256(body)
	digest := hex.EncodeToString(d[:])
	check := func(want string) {
		t.Helper()
		got, err := checkVaultCopy(t.Context(), dir, file, digest)
		if err != nil || got != want {
			t.Fatalf("copy check = %q, %v; want %s", got, err, want)
		}
	}
	check("missing")
	if err := os.WriteFile(path, body, 0600); err != nil {
		t.Fatal(err)
	}
	check("matches")
	if err := os.WriteFile(path, []byte("different bytes fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	check("changed")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("other.age", path); err != nil {
		t.Fatal(err)
	}
	if _, err := checkVaultCopy(t.Context(), dir, file, digest); err == nil {
		t.Fatal("followed symlink")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := checkVaultCopy(t.Context(), dir, file, digest); err == nil {
		t.Fatal("accepted a FIFO as a vault copy")
	}
}

func TestVaultCopyRouteRequiresOriginAndRecordedFingerprint(t *testing.T) {
	vault, stage := filepath.Join(t.TempDir(), "vault"), filepath.Join(t.TempDir(), "stage")
	for _, dir := range []string{vault, stage} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	key, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	h, endpoints := inventoryFixture(t, InventoryOptions{StageArchive: StageArchiveOptions{
		ID: "copy-entry", StageDirectory: stage, VaultDirectory: vault, Recipient: key.Recipient().String(),
	}})
	const route = "/staged-archives/copy-entry/check-copy"
	now := time.Now()
	body := []byte("known encrypted archive fixture")
	sum := sha256.Sum256(body)
	fingerprint := hex.EncodeToString(sum[:])
	if err := endpoints.archive.db.ReserveStageArchive(t.Context(), "copy-entry", now); err != nil {
		t.Fatal(err)
	}
	if err := endpoints.archive.db.FinishStageArchive(t.Context(), "copy-entry", fingerprint, now); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(vault, "copy-entry.age")
	if err := os.WriteFile(path, body, 0600); err != nil {
		t.Fatal(err)
	}
	selected := map[string]string{"ciphertextSHA256": fingerprint}
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, route, selected, inventoryOrigin, false), http.StatusUnauthorized)
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, route, selected, "https://elsewhere.example.test", true), http.StatusForbidden)
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, route, map[string]string{"ciphertextSHA256": hex.EncodeToString(make([]byte, 32))}, inventoryOrigin, true), http.StatusConflict)
	matched := assertDecoded[map[string]string](t, inventoryRequest(t, h, http.MethodPost, route, selected, inventoryOrigin, true), http.StatusOK)
	if matched["status"] != "matches" {
		t.Fatalf("unexpected matching copy status: %+v", matched)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	absent := assertDecoded[map[string]string](t, inventoryRequest(t, h, http.MethodPost, route, selected, inventoryOrigin, true), http.StatusOK)
	if absent["status"] != "missing" {
		t.Fatalf("unexpected missing copy status: %+v", absent)
	}
}
