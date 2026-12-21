//go:build linux

package controller

import (
	"net/http"
	"strings"
	"testing"
)

// Only one backup or vault operation runs at a time. Every route that reads
// or changes the vault must answer "busy" while another one holds the slot,
// and must free nothing it did not take.
func TestVaultRoutesWaitForTheRunningOperation(t *testing.T) {
	f := newQuarantineFixture(t, func(o *StageArchiveOptions) {
		o.AllowEncryptedExport, o.AllowQuarantineDelete = "1", "1"
	}, []string{"keeper"}, map[string]bool{"keeper": true})
	digest := f.digests["keeper"]
	plan := strings.Repeat("c", 64)
	route := func(suffix string) string { return "/staged-archives/keeper/" + suffix }
	requests := []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, route("check-copy"), map[string]string{"ciphertextSHA256": digest}},
		{http.MethodPost, route("export"), map[string]string{"ciphertextSHA256": digest}},
		{http.MethodPost, route("quarantine"), map[string]string{"ciphertextSHA256": digest, "planSHA256": plan, "confirmArchive": "keeper.age"}},
		{http.MethodPost, route("return-from-quarantine"), map[string]string{"ciphertextSHA256": digest, "confirmArchive": "keeper.age"}},
		{http.MethodPost, route("retire-missing"), map[string]string{"ciphertextSHA256": digest, "confirmArchive": "keeper.age"}},
		{http.MethodPost, route("quarantine-review"), map[string]string{"ciphertextSHA256": digest}},
		{http.MethodPost, route("quarantine-delete"), map[string]string{"ciphertextSHA256": digest, "confirmArchive": "keeper.age"}},
		{http.MethodPost, "/retention-plan", nil},
		{http.MethodPost, "/staged-archive", nil},
		{http.MethodPost, "/staged-archive/allocate", nil},
	}
	f.e.archive.slot <- struct{}{}
	for _, req := range requests {
		rec := inventoryRequest(t, f.h, req.method, req.path, req.body, inventoryOrigin, true)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "already running") && !strings.Contains(rec.Body.String(), "being captured") {
			t.Errorf("%s %s while busy answered %d: %s", req.method, req.path, rec.Code, rec.Body)
		}
	}
	if len(f.e.archive.slot) != 1 {
		t.Fatal("a refused request released the running operation's slot")
	}
	<-f.e.archive.slot

	// A second encrypted download waits for the first one.
	f.e.archive.exportSlot <- struct{}{}
	rec := inventoryRequest(t, f.h, http.MethodPost, route("export"), map[string]string{"ciphertextSHA256": digest}, inventoryOrigin, true)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "download") {
		t.Fatalf("second download answered %d: %s", rec.Code, rec.Body)
	}
	<-f.e.archive.exportSlot
}

// Without a recovery verifier the retention review is not offered at all.
func TestRetentionPlanNeedsVerifier(t *testing.T) {
	opts, _, _ := stageArchiveBase(t)
	h, _ := inventoryFixture(t, InventoryOptions{StageArchive: opts})
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, "/retention-plan", nil, inventoryOrigin, true), http.StatusNotFound)
}
