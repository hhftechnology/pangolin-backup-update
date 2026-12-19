//go:build linux

package controller

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

// basicArchiveStore hides the v17 lookups, like an older store.
type basicArchiveStore struct{ stageArchiveStore }

// brokenWriter accepts headers but fails the body, like a dropped download.
type brokenWriter struct{ *httptest.ResponseRecorder }

func (brokenWriter) Write([]byte) (int, error) { return 0, errors.New("connection reset") }

func TestEncryptedExportEdges(t *testing.T) {
	if got := exportWriteTimeout(1 << 30); got <= 2*time.Minute {
		t.Errorf("a 1 GiB download got only %s", got)
	}
	if got := exportWriteTimeout(10); got != 2*time.Minute {
		t.Errorf("a tiny download got %s", got)
	}

	f := newQuarantineFixture(t, func(o *StageArchiveOptions) { o.AllowEncryptedExport = "1" }, []string{"keeper"}, map[string]bool{"keeper": true})
	digest := f.digests["keeper"]
	export := func() *httptest.ResponseRecorder {
		return inventoryRequest(t, f.h, http.MethodPost, "/staged-archives/keeper/export", map[string]string{"ciphertextSHA256": digest}, inventoryOrigin, true)
	}

	// An older store without direct lookups still finds the archive.
	original := f.e.archive.db
	f.e.archive.db = basicArchiveStore{original}
	entry, err := f.e.archive.lookupArchiveEntry(t.Context(), "keeper")
	if err != nil || entry == nil || entry.CiphertextSHA256 != digest {
		t.Fatalf("history lookup: %+v %v", entry, err)
	}
	if entry, err := f.e.archive.lookupArchiveEntry(t.Context(), "absent"); entry != nil || err != nil {
		t.Fatalf("history lookup of an unknown archive: %+v %v", entry, err)
	}
	f.e.archive.db = original

	// A download that drops mid-body records no export.
	r := httptest.NewRequest(http.MethodPost, inventoryOrigin+"/api/v1/staged-archives/keeper/export", strings.NewReader(`{"ciphertextSHA256":"`+digest+`"}`))
	r.Header.Set("Origin", inventoryOrigin)
	r.Header.Set("Content-Type", "application/json")
	r.SetBasicAuth("operator", inventoryToken)
	f.h.ServeHTTP(brokenWriter{httptest.NewRecorder()}, r)
	history, err := f.e.db.(*state.Store).History(t.Context(), 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range history {
		if e.Action == "backup_exported" {
			t.Fatal("recorded an export that did not finish")
		}
	}

	quarantine := filepath.Join(f.opts.VaultDirectory, quarantineDir)
	if err := os.Mkdir(quarantine, 0755); err != nil {
		t.Fatal(err)
	}
	if rec := export(); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("export beside a readable quarantine answered %d", rec.Code)
	}
	if err := os.Remove(quarantine); err != nil {
		t.Fatal(err)
	}
	if err := f.e.db.(*state.Store).Close(); err != nil {
		t.Fatal(err)
	}
	if rec := export(); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("export with a closed store answered %d", rec.Code)
	}
}
