//go:build linux

package controller

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

// Keep the real SQLite implementation for every step except the failing one.
type failingArchive struct {
	*state.Store
	fail string
}

func (s failingArchive) StageArchive(ctx context.Context, id string) (*state.StageArchive, error) {
	if s.fail == "attempt" {
		return nil, io.ErrUnexpectedEOF
	}
	return s.Store.StageArchive(ctx, id)
}

func (s failingArchive) StageArchiveEntryByID(ctx context.Context, id string) (*state.StageArchiveEntry, error) {
	if s.fail == "identity" {
		return nil, io.ErrUnexpectedEOF
	}
	return s.Store.StageArchiveEntryByID(ctx, id)
}

func (s failingArchive) ActiveManualStageID(ctx context.Context, id string) (string, error) {
	if s.fail == "active" {
		return "", io.ErrUnexpectedEOF
	}
	return s.Store.ActiveManualStageID(ctx, id)
}

func (s failingArchive) ReserveScopedStageArchive(ctx context.Context, id string, at time.Time, scope string) error {
	if s.fail == "reserve" {
		return io.ErrUnexpectedEOF
	}
	return s.Store.ReserveScopedStageArchive(ctx, id, at, scope)
}

func (s failingArchive) FinishStageArchiveResult(ctx context.Context, id, digest string, warn bool, failure string, at time.Time) error {
	if s.fail == "finish" {
		return io.ErrUnexpectedEOF
	}
	return s.Store.FinishStageArchiveResult(ctx, id, digest, warn, failure, at)
}

func (s failingArchive) RetireMissingArchive(ctx context.Context, id, scope, digest string, at time.Time) error {
	if s.fail == "retire" {
		return state.ErrRetentionStateChanged
	}
	return s.Store.RetireMissingArchive(ctx, id, scope, digest, at)
}

func TestManualArchiveCannotClaimSuccessAfterStoreFailure(t *testing.T) {
	h, e, opts := manualArchiveFixture(t)
	a := e.archive
	db := a.db.(*state.Store)
	for _, tc := range []struct{ step, method, reason string }{
		{"active", "GET", "active manual"}, {"attempt", "GET", "archive attempt"},
		{"active", "POST", "active manual"}, {"reserve", "POST", "reserve"}, {"finish", "POST", "completion"},
	} {
		a.db = failingArchive{db, tc.step}
		w := inventoryRequest(t, h, tc.method, "/staged-archive", nil, inventoryOrigin, true)
		assertStatus(t, w, 503)
		if !strings.Contains(w.Body.String(), tc.reason) || len(a.slot) != 0 {
			t.Fatalf("%s: %s", tc.step, w.Body)
		}
	}
	if attempt, err := db.StageArchive(t.Context(), opts.ID); err != nil || attempt == nil || attempt.Status == "sealed" {
		t.Fatalf("lost unresolved attempt: %+v %v", attempt, err)
	}
}

func TestArchiveOperationsRequireReadableState(t *testing.T) {
	f := newQuarantineFixture(t, func(o *StageArchiveOptions) {
		o.AllowEncryptedExport = "1"
		o.AllowQuarantineDelete = "1"
	}, []string{"gone"}, nil)
	a := f.e.archive
	db := a.db.(*state.Store)
	a.config.RescueMailbox = t.TempDir()
	const path = "/staged-archives/gone/"
	for _, route := range []string{"check-copy", "export", "quarantine", "quarantine-review", "quarantine-delete", "recovery-challenge", "recovery-receipt", "rescue-stage"} {
		if got := f.post(t, path+route, "{"); got != 400 {
			t.Errorf("malformed %s returned %d", route, got)
		}
	}
	digest := map[string]string{"ciphertextSHA256": f.digests["gone"]}
	confirm := map[string]string{"ciphertextSHA256": f.digests["gone"], "confirmArchive": "gone.age"}
	a.db = failingArchive{db, "attempt"}
	assertStatus(t, inventoryRequest(t, f.h, "POST", path+"check-copy", digest, inventoryOrigin, true), 503)
	a.db = failingArchive{db, "identity"}
	assertStatus(t, inventoryRequest(t, f.h, "POST", path+"export", digest, inventoryOrigin, true), 503)
	assertStatus(t, inventoryRequest(t, f.h, "POST", path+"retire-missing", confirm, inventoryOrigin, true), 503)
	a.db = failingArchive{db, "retire"}
	assertStatus(t, inventoryRequest(t, f.h, "POST", path+"retire-missing", confirm, inventoryOrigin, true), 409)
	a.db = db
	a.verifier.db = &receiptRead{db, 1}
	assertStatus(t, inventoryRequest(t, f.h, "GET", "/staged-archive", nil, "", true), 503)
	a.verifier.db = db
	if err := os.WriteFile(filepath.Join(f.opts.VaultDirectory, quarantineDir), []byte("unexpected"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path string
		body any
	}{
		{"/retention-plan", nil}, {path + "quarantine-review", digest}, {path + "quarantine-delete", confirm}, {path + "retire-missing", confirm},
		{path + "quarantine", map[string]string{"ciphertextSHA256": f.digests["gone"], "confirmArchive": "gone.age", "planSHA256": strings.Repeat("a", 64)}},
	} {
		if got := f.post(t, tc.path, tc.body); got != 503 {
			t.Errorf("unreadable quarantine %s returned %d", tc.path, got)
		}
	}
	assertStatus(t, inventoryRequest(t, f.h, "GET", "/staged-archive", nil, "", true), 503)
	a.config.VaultDirectory = filepath.Join(t.TempDir(), "missing")
	assertStatus(t, inventoryRequest(t, f.h, "POST", path+"retire-missing", confirm, inventoryOrigin, true), 503)
	assertStatus(t, inventoryRequest(t, f.h, "POST", path+"export", digest, inventoryOrigin, true), 503)
	if entry, err := db.StageArchiveEntryByID(t.Context(), "gone"); err != nil || entry == nil || entry.Substatus == "retired" {
		t.Fatal("unverified missing file was retired")
	}
	if len(a.slot)+len(a.exportSlot) != 0 {
		t.Fatal("archive operation slot leaked")
	}
}

func TestBasicArchiveStoreSupportsOnlyItsEnrolledOperations(t *testing.T) {
	f := newQuarantineFixture(t, nil, []string{"keeper"}, nil)
	a := f.e.archive
	a.config.RescueMailbox = t.TempDir()
	a.db = basicArchiveStore{a.db}
	a.verifier.db = struct{ recoveryReceiptStore }{a.verifier.db}
	ctx := t.Context()
	if id, err := a.currentManualStageID(ctx); err != nil || id != "keeper" {
		t.Fatal(id, err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := a.lookupArchiveEntry(cancelled, "keeper"); err == nil {
		t.Fatal("ignored history failure")
	}
	if err := a.db.ReserveScopedStageArchive(ctx, "another", time.Now(), a.scope); err != nil {
		t.Fatal(err)
	}
	if err := a.finishStageArchive(ctx, "another", "", "", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	const path = "/staged-archives/keeper/"
	for _, tc := range []struct{ method, route string }{{"DELETE", "recovery-challenge"}, {"POST", "retire-missing"}, {"GET", "rescue-stage"}, {"DELETE", "rescue-stage"}} {
		assertStatus(t, inventoryRequest(t, f.h, tc.method, path+tc.route, nil, inventoryOrigin, true), 404)
	}
	assertStatus(t, inventoryRequest(t, f.h, "POST", "/retention-plan", nil, inventoryOrigin, true), 200)
	body := map[string]string{"ciphertextSHA256": f.digests["keeper"]}
	assertStatus(t, inventoryRequest(t, f.h, "POST", path+"quarantine-review", body, inventoryOrigin, true), 200)
	if err := a.afterScheduledArchive(ctx, "scheduled-pangolin-20260101", f.digests["keeper"]); err != nil {
		t.Fatalf("superseded slot should leave files alone: %v", err)
	}
	if err := a.afterScheduledArchive(ctx, "keeper", f.digests["keeper"]); !errors.Is(err, errQuarantineConflict) {
		t.Fatal("manual archive triggered automatic retention")
	}
	body["confirmArchive"] = "keeper.age"
	body["planSHA256"] = strings.Repeat("c", 64)
	assertStatus(t, inventoryRequest(t, f.h, "POST", path+"quarantine", body, inventoryOrigin, true), 409)
}

type failingDownload struct {
	*httptest.ResponseRecorder
	deadline, failAt int
}

func (w *failingDownload) SetWriteDeadline(time.Time) error {
	w.deadline++
	if w.deadline == w.failAt {
		return io.ErrClosedPipe
	}
	return nil
}

func TestExportReleasesSlotsOnDeadlineFailure(t *testing.T) {
	f := newQuarantineFixture(t, func(o *StageArchiveOptions) { o.AllowEncryptedExport = "1" }, []string{"keeper"}, map[string]bool{"keeper": true})
	a := f.e.archive
	a.maxBytes = 200 << 20
	for _, n := range []int{1, 2} {
		w := &failingDownload{ResponseRecorder: httptest.NewRecorder(), failAt: n}
		r := httptest.NewRequest("POST", inventoryOrigin+"/api/v1/staged-archives/keeper/export", strings.NewReader(`{"ciphertextSHA256":"`+f.digests["keeper"]+`"}`))
		r.SetBasicAuth("operator", inventoryToken)
		r.Header.Set("Origin", inventoryOrigin)
		r.Header.Set("Content-Type", "application/json")
		f.h.ServeHTTP(w, r)
		if w.Code != http.StatusServiceUnavailable || w.Header().Get("Content-Disposition") != "" {
			t.Fatalf("deadline %d: %d %s", n, w.Code, w.Body)
		}
		if len(a.slot)+len(a.exportSlot) != 0 {
			t.Fatal("download blocked later vault operations")
		}
	}
}

func TestLedgerExportPreservesPreviousSnapshotOnFailure(t *testing.T) {
	_, e, opts := manualArchiveFixture(t)
	a := e.archive
	a.config.LedgerExport = "1"
	target := filepath.Join(opts.VaultDirectory, "ledger-latest.json.age")
	if err := os.WriteFile(target, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	a.exportLedgerSnapshot(cancelled)
	a.config.StageDirectory = filepath.Join(t.TempDir(), "missing")
	a.exportLedgerSnapshot(t.Context())
	if _, _, err := a.publishDetailed(t.Context(), "unavailable"); err == nil {
		t.Fatal("published without a workspace")
	}
	a.config.StageDirectory = opts.StageDirectory
	a.config.Recipient = "invalid"
	a.exportLedgerSnapshot(t.Context())
	if data, err := os.ReadFile(target); err != nil || string(data) != "original" {
		t.Fatal("lost old ledger")
	}
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	a.config.Recipient = opts.Recipient
	a.exportLedgerSnapshot(t.Context())
	if _, err := os.Stat(filepath.Join(opts.VaultDirectory, ".ledger-latest.json.age.tmp")); !os.IsNotExist(err) {
		t.Fatal("temporary ledger left after failed rename")
	}
}
