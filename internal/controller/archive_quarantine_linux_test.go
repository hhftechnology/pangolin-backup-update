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

	"filippo.io/age"
)

type quarantineFixture struct {
	h       http.Handler
	e       *inventoryEndpoints
	opts    StageArchiveOptions
	digests map[string]string
}

// newQuarantineFixture seals one archive per id. Only ids in onDisk get a
// vault file.
func newQuarantineFixture(t *testing.T, change func(*StageArchiveOptions), ids []string, onDisk map[string]bool) quarantineFixture {
	t.Helper()
	public, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := age.GenerateHybridIdentity()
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
	f := quarantineFixture{h: h, e: e, opts: opts, digests: map[string]string{}}
	for _, id := range ids {
		body := []byte("vault copy for " + id)
		sum := sha256.Sum256(body)
		f.digests[id] = hex.EncodeToString(sum[:])
		if onDisk[id] {
			if err := os.WriteFile(filepath.Join(opts.VaultDirectory, id+".age"), body, 0600); err != nil {
				t.Fatal(err)
			}
		}
		now := time.Now().Add(-time.Minute)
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
