//go:build linux

package controller

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	agelib "filippo.io/age"
	"github.com/hhftechnology/pangolin-backup-update/internal/rescueproof"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

type quarantineFixture struct {
	h       http.Handler
	e       *inventoryEndpoints
	opts    StageArchiveOptions
	digests map[string]string
	private ed25519.PrivateKey
}

// newQuarantineFixture seals one archive per id. Only ids in onDisk get a
// vault file.
func newQuarantineFixture(t *testing.T, change func(*StageArchiveOptions), ids []string, onDisk map[string]bool) quarantineFixture {
	return newAgedQuarantineFixture(t, change, ids, onDisk, time.Minute)
}

func newAgedQuarantineFixture(t *testing.T, change func(*StageArchiveOptions), ids []string, onDisk map[string]bool, age time.Duration) quarantineFixture {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := agelib.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	opts := StageArchiveOptions{
		ID: "keeper", Recipient: key.Recipient().String(),
		StageDirectory: t.TempDir(), VaultDirectory: t.TempDir(), StackStageDirectory: t.TempDir(), SQLiteSourceDirectory: t.TempDir(),
		RetentionScopeID: "quarantine-review", RetentionKeep: "1", RecoveryVerifier: hex.EncodeToString(public), RetentionQuarantine: "1",
	}
	if change != nil {
		change(&opts)
	}
	for _, path := range []string{opts.StageDirectory, opts.VaultDirectory, opts.StackStageDirectory, opts.SQLiteSourceDirectory} {
		if err := os.Chmod(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	h, e := inventoryFixture(t, InventoryOptions{StageArchive: opts})
	f := quarantineFixture{h: h, e: e, opts: opts, digests: map[string]string{}, private: private}
	for _, id := range ids {
		body := []byte("vault copy for " + id)
		sum := sha256.Sum256(body)
		f.digests[id] = hex.EncodeToString(sum[:])
		if onDisk[id] {
			if err := os.WriteFile(filepath.Join(opts.VaultDirectory, id+".age"), body, 0600); err != nil {
				t.Fatal(err)
			}
		}
		now := time.Now().Add(-age)
		if e.archive.scope != "" {
			if err := e.archive.db.ReserveScopedStageArchive(t.Context(), id, now, e.archive.scope); err != nil {
				t.Fatal(err)
			}
			if err := e.archive.db.FinishStageArchive(t.Context(), id, f.digests[id], now); err != nil {
				t.Fatal(err)
			}
		}
	}
	return f
}

func (f quarantineFixture) post(t *testing.T, path string, body any) int {
	t.Helper()
	return inventoryRequest(t, f.h, http.MethodPost, path, body, inventoryOrigin, true).Code
}

func TestRetireMissingArchive(t *testing.T) {
	f := newQuarantineFixture(t, nil, []string{"gone", "present", "held", "parked"}, map[string]bool{"present": true, "held": false, "parked": false})
	quarantine := filepath.Join(f.opts.VaultDirectory, quarantineDir)
	if err := os.Mkdir(quarantine, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(quarantine, "parked.age"), []byte("vault copy for parked"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := f.e.archive.db.SetStageArchiveProtection(t.Context(), "held", f.digests["held"], true); err != nil {
		t.Fatal(err)
	}
	retire := func(id, digest string) map[string]string {
		return map[string]string{"ciphertextSHA256": digest, "confirmArchive": id + ".age"}
	}
	route := func(id string) string { return "/staged-archives/" + id + "/retire-missing" }

	if code := inventoryRequest(t, f.h, http.MethodPost, route("gone"), retire("gone", f.digests["gone"]), "https://elsewhere.example.test", true).Code; code != http.StatusForbidden {
		t.Fatalf("cross-origin retire returned %d", code)
	}
	for name, c := range map[string]struct {
		id   string
		body any
	}{
		"wrong confirmation": {"gone", map[string]string{"ciphertextSHA256": f.digests["gone"], "confirmArchive": "other.age"}},
		"bad digest":         {"gone", retire("gone", "ABC")},
		"bad id":             {"Gone", retire("Gone", f.digests["gone"])},
		"extra field":        {"gone", map[string]string{"ciphertextSHA256": f.digests["gone"], "confirmArchive": "gone.age", "x": "y"}},
	} {
		if code := f.post(t, route(c.id), c.body); code != http.StatusBadRequest {
			t.Fatalf("%s returned %d", name, code)
		}
	}
	for name, c := range map[string]struct{ id, digest string }{
		"unknown archive":   {"unknown", f.digests["gone"]},
		"digest mismatch":   {"gone", f.digests["present"]},
		"protected archive": {"held", f.digests["held"]},
		"file present":      {"present", f.digests["present"]},
		"file quarantined":  {"parked", f.digests["parked"]},
	} {
		if code := f.post(t, route(c.id), retire(c.id, c.digest)); code != http.StatusConflict {
			t.Fatalf("%s returned %d", name, code)
		}
	}
	got := assertDecoded[stageArchiveResponse](t, inventoryRequest(t, f.h, http.MethodPost, route("gone"), retire("gone", f.digests["gone"]), inventoryOrigin, true), http.StatusOK)
	found := false
	for _, entry := range got.History {
		if entry.ID == "gone" {
			found = entry.Substatus == "retired"
		}
	}
	if !found {
		t.Fatalf("missing archive was not retired: %+v", got.History)
	}
	if code := f.post(t, route("gone"), retire("gone", f.digests["gone"])); code != http.StatusConflict {
		t.Fatalf("second retire returned %d", code)
	}

	f.e.archive.slot <- struct{}{}
	if code := f.post(t, route("present"), retire("present", f.digests["present"])); code != http.StatusConflict {
		t.Fatalf("busy retire returned %d", code)
	}
	<-f.e.archive.slot
}

func TestQuarantineRoutesRefuseBadRequests(t *testing.T) {
	disabled := newQuarantineFixture(t, func(o *StageArchiveOptions) { o.RetentionQuarantine = "" }, []string{"older"}, map[string]bool{"older": true})
	move := func(id, digest, plan string) map[string]string {
		m := map[string]string{"ciphertextSHA256": digest, "confirmArchive": id + ".age"}
		if plan != "" {
			m["planSHA256"] = plan
		}
		return m
	}
	digest := disabled.digests["older"]
	plan := strings.Repeat("b", 64)
	if code := disabled.post(t, "/staged-archives/older/quarantine", move("older", digest, plan)); code != http.StatusNotFound {
		t.Fatalf("quarantine while disabled returned %d", code)
	}

	f := newQuarantineFixture(t, nil, []string{"older", "keeper"}, map[string]bool{"older": true, "keeper": true})
	digest = f.digests["older"]
	if code := inventoryRequest(t, f.h, http.MethodPost, "/staged-archives/older/quarantine", move("older", digest, plan), "https://elsewhere.example.test", true).Code; code != http.StatusForbidden {
		t.Fatalf("cross-origin quarantine returned %d", code)
	}
	for name, c := range map[string]struct {
		path string
		body any
	}{
		"move without plan":     {"/staged-archives/older/quarantine", move("older", digest, "")},
		"move with bad plan":    {"/staged-archives/older/quarantine", move("older", digest, "PLAN")},
		"restore with plan":     {"/staged-archives/older/return-from-quarantine", move("older", digest, plan)},
		"wrong confirmation":    {"/staged-archives/older/quarantine", map[string]string{"ciphertextSHA256": digest, "planSHA256": plan, "confirmArchive": "keeper.age"}},
		"uppercase fingerprint": {"/staged-archives/older/return-from-quarantine", move("older", strings.ToUpper(digest), "")},
	} {
		if code := f.post(t, c.path, c.body); code != http.StatusBadRequest {
			t.Fatalf("%s returned %d", name, code)
		}
	}
	// No rehearsal evidence exists, so no plan can match.
	if code := f.post(t, "/staged-archives/older/quarantine", move("older", digest, plan)); code != http.StatusConflict {
		t.Fatalf("unplanned quarantine returned %d", code)
	}
	// Nothing is in quarantine, so a restore cannot find the file.
	if code := f.post(t, "/staged-archives/older/return-from-quarantine", move("older", digest, "")); code != http.StatusServiceUnavailable {
		t.Fatalf("restore of an unquarantined archive returned %d", code)
	}
	if code := f.post(t, "/staged-archives/older/return-from-quarantine", move("older", f.digests["keeper"], "")); code != http.StatusConflict {
		t.Fatalf("restore with the wrong fingerprint returned %d", code)
	}
	f.e.archive.slot <- struct{}{}
	if code := f.post(t, "/staged-archives/older/return-from-quarantine", move("older", digest, "")); code != http.StatusConflict {
		t.Fatalf("busy restore returned %d", code)
	}
	<-f.e.archive.slot
}

func TestDeleteQuarantinedArchiveAfterReview(t *testing.T) {
	allow := func(o *StageArchiveOptions) { o.AllowQuarantineDelete = "1" }
	f := newAgedQuarantineFixture(t, allow, []string{"older", "keeper"}, map[string]bool{"older": true, "keeper": true}, 72*time.Hour)
	ctx := t.Context()
	c := assertDecoded[rescueproof.Challenge](t, inventoryRequest(t, f.h, http.MethodPost, "/staged-archives/keeper/recovery-challenge",
		map[string]string{"ciphertextSHA256": f.digests["keeper"]}, inventoryOrigin, true), http.StatusCreated)
	proof, err := rescueproof.Sign(c, f.private, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	assertStatus(t, inventoryRequest(t, f.h, http.MethodPost, "/staged-archives/keeper/recovery-receipt", proof, inventoryOrigin, true), http.StatusOK)

	// Record a quarantine move two days ago, as the scheduled worker would have.
	err = f.e.archive.runQuarantineRelocation(ctx, ctx, func(state.RetentionSnapshot) error { return nil },
		func(state.RetentionSnapshot) (*state.QuarantineRelocation, error) {
			if err := moveVaultArchiveWithLimit(ctx, f.opts.VaultDirectory, "older.age", f.digests["older"], false, 0); err != nil {
				return nil, err
			}
			return &state.QuarantineRelocation{ID: "older", Digest: f.digests["older"], MovedAt: time.Now().Add(-48 * time.Hour)}, nil
		})
	if err != nil {
		t.Fatal(err)
	}

	const reviewRoute = "/staged-archives/older/quarantine-review"
	const deleteRoute = "/staged-archives/older/quarantine-delete"
	reviewBody := map[string]string{"ciphertextSHA256": f.digests["older"]}
	deleteBody := map[string]string{"ciphertextSHA256": f.digests["older"], "confirmArchive": "older.age"}
	if code := inventoryRequest(t, f.h, http.MethodPost, reviewRoute, reviewBody, "https://elsewhere.example.test", true).Code; code != http.StatusForbidden {
		t.Fatalf("cross-origin review returned %d", code)
	}
	if code := f.post(t, reviewRoute, map[string]string{"ciphertextSHA256": "nope"}); code != http.StatusBadRequest {
		t.Fatalf("bad review returned %d", code)
	}
	f.e.archive.slot <- struct{}{}
	if code := f.post(t, reviewRoute, reviewBody); code != http.StatusConflict {
		t.Fatalf("busy review returned %d", code)
	}
	if code := f.post(t, deleteRoute, deleteBody); code != http.StatusConflict {
		t.Fatalf("busy delete returned %d", code)
	}
	<-f.e.archive.slot
	review := assertDecoded[quarantineCloseout](t, inventoryRequest(t, f.h, http.MethodPost, reviewRoute, reviewBody, inventoryOrigin, true), http.StatusOK)
	if review.Status != "reviewed" || !review.CanDelete || review.KeeperID != "keeper" {
		t.Fatalf("aged quarantine not deletable: %+v", review)
	}

	if code := inventoryRequest(t, f.h, http.MethodPost, deleteRoute, deleteBody, "https://elsewhere.example.test", true).Code; code != http.StatusForbidden {
		t.Fatalf("cross-origin delete returned %d", code)
	}
	for name, body := range map[string]any{
		"wrong confirmation": map[string]string{"ciphertextSHA256": f.digests["older"], "confirmArchive": "keeper.age"},
		"bad digest":         map[string]string{"ciphertextSHA256": "nope", "confirmArchive": "older.age"},
	} {
		if code := f.post(t, deleteRoute, body); code != http.StatusBadRequest {
			t.Fatalf("%s returned %d", name, code)
		}
	}
	if code := f.post(t, "/staged-archives/keeper/quarantine-delete", map[string]string{"ciphertextSHA256": f.digests["keeper"], "confirmArchive": "keeper.age"}); code != http.StatusConflict {
		t.Fatalf("deleting an archive outside quarantine returned %d", code)
	}
	assertDecoded[stageArchiveResponse](t, inventoryRequest(t, f.h, http.MethodPost, deleteRoute, deleteBody, inventoryOrigin, true), http.StatusOK)
	if _, err := os.Stat(filepath.Join(f.opts.VaultDirectory, quarantineDir, "older.age")); !os.IsNotExist(err) {
		t.Fatalf("quarantined archive still present: %v", err)
	}
	if code := f.post(t, deleteRoute, deleteBody); code != http.StatusConflict {
		t.Fatalf("second delete returned %d", code)
	}

	disabled := newQuarantineFixture(t, nil, []string{"older"}, map[string]bool{"older": true})
	if code := disabled.post(t, deleteRoute, deleteBody); code != http.StatusNotFound {
		t.Fatalf("delete without opt-in returned %d", code)
	}
	off := newQuarantineFixture(t, func(o *StageArchiveOptions) { o.RetentionQuarantine = "" }, []string{"older"}, map[string]bool{"older": true})
	if code := off.post(t, reviewRoute, reviewBody); code != http.StatusNotFound {
		t.Fatalf("review without quarantine returned %d", code)
	}
}
