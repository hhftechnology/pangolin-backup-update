package controller

import (
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"filippo.io/age"
)

func TestArchivePreflightDoesNotReserveOrTouchDestination(t *testing.T) {
	root := t.TempDir()
	stage, vault := filepath.Join(root, "stage"), filepath.Join(root, "vault")
	for _, dir := range []string{stage, vault} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	input := filepath.Join(stage, "fixture")
	if err := os.WriteFile(input, []byte("known staged bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	key, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	h, endpoints := inventoryFixture(t, InventoryOptions{StageArchive: StageArchiveOptions{
		ID: "fixture", StageDirectory: stage, VaultDirectory: vault, Recipient: key.Recipient().String(),
	}})
	const route = stageArchivePath + "/preflight"
	assertStatus(t, inventoryRequest(t, h, http.MethodGet, route, nil, "", false), http.StatusUnauthorized)
	read := func() archivePreflight {
		t.Helper()
		response := inventoryRequest(t, h, http.MethodGet, route, nil, "", true)
		if strings.Contains(response.Body.String(), root) || strings.Contains(response.Body.String(), key.Recipient().String()) {
			t.Fatal("serialized a private enrollment field")
		}
		return assertDecoded[archivePreflight](t, response, http.StatusOK)
	}
	if got := read(); got.State != "reviewed" || got.PreparedEntries != 1 || got.PreparedBytes != 18 || got.Source != "staged" {
		t.Fatalf("wrong metadata review: %+v", got)
	}
	items, err := os.ReadDir(vault)
	if err != nil || len(items) != 0 {
		t.Fatalf("preflight wrote to vault: %v", err)
	}
	attempt, err := endpoints.archive.db.StageArchive(t.Context(), "fixture")
	if err != nil || attempt != nil {
		t.Fatalf("preflight reserved an attempt: %+v %v", attempt, err)
	}
	target := filepath.Join(vault, "fixture.age")
	if err := os.WriteFile(target, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := read(); got.State != "blocked" || got.Reason != "destination-exists" {
		t.Fatalf("did not hold occupied destination: %+v", got)
	}
	if bytes, err := os.ReadFile(target); err != nil || string(bytes) != "existing" {
		t.Fatalf("preflight changed an existing file: %v", err)
	}
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(input); err != nil {
		t.Fatal(err)
	}
	if got := read(); got.State != "blocked" || got.Reason != "stage-invalid" {
		t.Fatalf("did not hold empty stage: %+v", got)
	}
}

func TestArchivePreflightBlocksMissingSQLite(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("live SQLite stage requires Linux")
	}
	root := t.TempDir()
	stage, vault, source := filepath.Join(root, "stage"), filepath.Join(root, "vault"), filepath.Join(root, "source")
	for _, dir := range []string{stage, vault, source} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	key, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	h, _ := inventoryFixture(t, InventoryOptions{StageArchive: StageArchiveOptions{
		ID: "fixture", StageDirectory: stage, VaultDirectory: vault, Recipient: key.Recipient().String(), SQLiteSourceDirectory: source,
	}})
	response := inventoryRequest(t, h, http.MethodGet, stageArchivePath+"/preflight", nil, "", true)
	if got := assertDecoded[archivePreflight](t, response, http.StatusOK); got.State != "blocked" || got.Reason != "sqlite-unavailable" || got.Source != "pangolin-sqlite" {
		t.Fatalf("missing SQLite source was not blocked: %+v", got)
	}
}
