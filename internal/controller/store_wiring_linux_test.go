package controller

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

// These features reach the store through optional interfaces. They were
// silently off while the interfaces and the store's methods disagreed.

func manualArchiveFixture(t *testing.T) (http.Handler, *inventoryEndpoints, StageArchiveOptions) {
	t.Helper()
	key, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	opts := StageArchiveOptions{
		ID: "manual-base", Recipient: key.Recipient().String(),
		StageDirectory: t.TempDir(), VaultDirectory: t.TempDir(), StackStageDirectory: t.TempDir(),
		SQLiteSourceDirectory: t.TempDir(), RetentionScopeID: "source",
	}
	for _, d := range []string{opts.StageDirectory, opts.VaultDirectory, opts.SQLiteSourceDirectory, opts.StackStageDirectory} {
		if err := os.Chmod(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	h, e := inventoryFixture(t, InventoryOptions{StageArchive: opts})
	return h, e, opts
}

func TestManualBackupCanBeTakenAgain(t *testing.T) {
	h, e, opts := manualArchiveFixture(t)
	ctx := t.Context()
	if e.archive.extDB() == nil {
		t.Fatal("the real store must provide the extended archive features")
	}
	digest := strings.Repeat("a", 64)
	if err := e.archive.db.ReserveScopedStageArchive(ctx, opts.ID, time.Now(), e.archive.scope); err != nil {
		t.Fatal(err)
	}
	if err := e.archive.db.FinishStageArchive(ctx, opts.ID, digest, time.Now()); err != nil {
		t.Fatal(err)
	}
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, "/staged-archive/allocate", "{}", inventoryOrigin, true), http.StatusBadRequest)
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, "/staged-archive/allocate", nil, "https://other.example.test", true), http.StatusForbidden)
	got := inventoryRequest(t, h, http.MethodPost, "/staged-archive/allocate", nil, inventoryOrigin, true)
	assertStatus(t, got, http.StatusOK)
	var status struct {
		StageID string `json:"stageId"`
	}
	if json.Unmarshal(got.Body.Bytes(), &status) != nil || status.StageID == "" || status.StageID == opts.ID {
		t.Fatalf("a new manual stage was not allocated: %s", got.Body.String())
	}
	// An unconfirmed attempt blocks the next one until it is marked reviewed.
	if err := e.archive.db.ReserveScopedStageArchive(ctx, status.StageID, time.Now(), e.archive.scope); err != nil {
		t.Fatal(err)
	}
	if err := e.archive.db.FinishStageArchive(ctx, status.StageID, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, "/staged-archive/allocate", nil, inventoryOrigin, true), http.StatusConflict)
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, "/staged-archives/"+status.StageID+"/acknowledge", nil, "https://other.example.test", true), http.StatusForbidden)
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, "/staged-archives/"+status.StageID+"/acknowledge", nil, inventoryOrigin, true), http.StatusOK)
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, "/staged-archive/allocate", nil, inventoryOrigin, true), http.StatusOK)
}

func TestOlderArchiveStaysExportableBeyondTheWindow(t *testing.T) {
	_, e, _ := manualArchiveFixture(t)
	ctx := t.Context()
	digest := strings.Repeat("d", 64)
	if err := e.archive.db.ReserveScopedStageArchive(ctx, "oldest", time.Now(), e.archive.scope); err != nil {
		t.Fatal(err)
	}
	if err := e.archive.db.FinishStageArchive(ctx, "oldest", digest, time.Now()); err != nil {
		t.Fatal(err)
	}
	for i := range state.StageArchiveHistoryLimit + 2 {
		id := "newer-" + itoa(int64(i))
		if err := e.archive.db.ReserveScopedStageArchive(ctx, id, time.Now(), e.archive.scope); err != nil {
			t.Fatal(err)
		}
	}
	found, err := e.archive.lookupArchiveEntry(ctx, "oldest")
	if err != nil || found == nil || found.CiphertextSHA256 != digest {
		t.Fatalf("archive outside the newest %d rows was not found: %v", state.StageArchiveHistoryLimit, err)
	}
}

func TestCleanupWarningIsRecorded(t *testing.T) {
	_, e, _ := manualArchiveFixture(t)
	ctx := t.Context()
	if err := e.archive.db.ReserveScopedStageArchive(ctx, "warned", time.Now(), e.archive.scope); err != nil {
		t.Fatal(err)
	}
	if err := e.archive.finishStageArchive(ctx, "warned", strings.Repeat("e", 64), "cleanup_warning", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	entry, err := e.archive.extDB().StageArchiveEntryByID(ctx, "warned")
	if err != nil || entry == nil || entry.Substatus != "cleanup_warning" {
		t.Fatalf("cleanup warning lost: %+v %v", entry, err)
	}
}

func TestSavedObservationsReachTheInventoryLists(t *testing.T) {
	h, e := inventoryFixture(t, InventoryOptions{})
	host, err := e.db.PutHost(t.Context(), state.Host{Name: "Primary", Role: "source", IP: "1.1.1.1", SSHPort: 22, SSHUser: "pabu", HostKeyFingerprint: fixturePin})
	if err != nil {
		t.Fatal(err)
	}
	domain, err := e.db.PutDomain(t.Context(), state.Domain{Name: "app.example.net", Provider: "manual", HostID: host.ID, RecordType: "A", ExpectedIP: "1.1.1.1"})
	if err != nil {
		t.Fatal(err)
	}
	ext := e.db.(inventoryExtendedStore)
	now := time.Now()
	if err := ext.SaveObservation(t.Context(), "preflight", host.ID, strings.Repeat("1", 64), "ok", "{}", now); err != nil {
		t.Fatal(err)
	}
	if err := ext.SaveObservation(t.Context(), "dns", domain.ID, strings.Repeat("2", 64), "match", "{}", now); err != nil {
		t.Fatal(err)
	}
	hosts := inventoryRequest(t, h, http.MethodGet, "/hosts", nil, "", true).Body.String()
	domains := inventoryRequest(t, h, http.MethodGet, "/domains", nil, "", true).Body.String()
	if !strings.Contains(hosts, `"kind":"preflight"`) || strings.Contains(hosts, `"kind":"dns"`) {
		t.Fatalf("hosts list observations: %s", hosts)
	}
	if !strings.Contains(domains, `"kind":"dns"`) || strings.Contains(domains, `"kind":"preflight"`) {
		t.Fatalf("domains list observations: %s", domains)
	}
	if got := observationsOfKind(nil, "dns"); len(got) != 0 {
		t.Fatal("empty filter")
	}
}
