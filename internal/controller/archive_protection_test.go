package controller

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestArchiveProtectionRequiresOriginAndExactSealedIdentity(t *testing.T) {
	h, endpoints := inventoryFixture(t, InventoryOptions{})
	now := time.Now()
	for _, id := range []string{"sealed", "pending"} {
		if err := endpoints.archive.db.ReserveStageArchive(t.Context(), id, now); err != nil {
			t.Fatal(err)
		}
	}
	digest := strings.Repeat("a", 64)
	if err := endpoints.archive.db.FinishStageArchive(t.Context(), "sealed", digest, now); err != nil {
		t.Fatal(err)
	}
	set := func(fingerprint string, protect bool) map[string]any {
		return map[string]any{"ciphertextSHA256": fingerprint, "protect": protect}
	}
	const path = "/staged-archives/sealed/protection"
	assertStatus(t, inventoryRequest(t, h, http.MethodPut, path, set(digest, true), inventoryOrigin, false), http.StatusUnauthorized)
	assertStatus(t, inventoryRequest(t, h, http.MethodPut, path, set(digest, true), "https://elsewhere.example.test", true), http.StatusForbidden)
	assertStatus(t, inventoryRequest(t, h, http.MethodPut, path, set(strings.Repeat("b", 64), true), inventoryOrigin, true), http.StatusConflict)
	assertStatus(t, inventoryRequest(t, h, http.MethodPut, path, map[string]string{"ciphertextSHA256": digest}, inventoryOrigin, true), http.StatusBadRequest)
	assertStatus(t, inventoryRequest(t, h, http.MethodPut, "/staged-archives/pending/protection", set(digest, true), inventoryOrigin, true), http.StatusConflict)
	got := assertDecoded[stageArchiveResponse](t,
		inventoryRequest(t, h, http.MethodPut, path, set(digest, true), inventoryOrigin, true), http.StatusOK)
	if len(got.History) != 2 || got.History[0].Protected || !got.History[1].Protected || got.History[1].CiphertextSHA256 != digest {
		t.Fatalf("unexpected protected archive: %+v", got)
	}
	assertStatus(t, inventoryRequest(t, h, http.MethodPut, path, set(digest, true), inventoryOrigin, true), http.StatusConflict)
	got = assertDecoded[stageArchiveResponse](t,
		inventoryRequest(t, h, http.MethodPut, path, set(digest, false), inventoryOrigin, true), http.StatusOK)
	if len(got.History) != 2 || got.History[1].Protected || got.History[1].Status != "sealed" {
		t.Fatalf("unprotect changed archive status: %+v", got)
	}
}
