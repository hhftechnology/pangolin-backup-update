package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/hhftechnology/pangolin-backup-update/internal/rescuestage"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

// fakeWorker answers staging tickets in a mailbox the way the local worker does.
func fakeWorker(t *testing.T, mailbox string, answer func(rescuestage.Request) rescuestage.Response) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	t.Cleanup(func() { cancel(); wg.Wait() })
	wg.Go(func() {
		for ctx.Err() == nil {
			entries, _ := rescuestage.Entries(mailbox)
			for _, entry := range entries {
				if !rescuestage.Ticket(entry) {
					continue
				}
				dir := filepath.Join(mailbox, entry.Name())
				env, err := rescuestage.Take(dir)
				if err != nil {
					continue
				}
				_ = rescuestage.Respond(dir, answer(env.Request))
			}
			time.Sleep(10 * time.Millisecond)
		}
	})
}

func rescueFixture(t *testing.T, mailbox bool) (http.Handler, *inventoryEndpoints, string, string) {
	t.Helper()
	key, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	opts := StageArchiveOptions{
		ID: "rescue-source", Recipient: key.Recipient().String(),
		StageDirectory: t.TempDir(), VaultDirectory: t.TempDir(), StackStageDirectory: t.TempDir(),
		SQLiteSourceDirectory: t.TempDir(), RetentionScopeID: "source",
	}
	dirs := []string{opts.StageDirectory, opts.VaultDirectory, opts.SQLiteSourceDirectory, opts.StackStageDirectory}
	if mailbox {
		opts.RescueMailbox = t.TempDir()
		dirs = append(dirs, opts.RescueMailbox)
	}
	for _, d := range dirs {
		if err := os.Chmod(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	h, e := inventoryFixture(t, InventoryOptions{StageArchive: opts})
	archive := []byte("rescue fixture archive")
	sum := sha256.Sum256(archive)
	digest := hex.EncodeToString(sum[:])
	if err := e.archive.db.ReserveScopedStageArchive(t.Context(), opts.ID, time.Now(), e.archive.scope); err != nil {
		t.Fatal(err)
	}
	if err := e.archive.db.FinishStageArchive(t.Context(), opts.ID, digest, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(opts.VaultDirectory, opts.ID+".age"), archive, 0600); err != nil {
		t.Fatal(err)
	}
	return h, e, opts.RescueMailbox, digest
}

func TestRescueStagingThroughWorker(t *testing.T) {
	h, e, mailbox, digest := rescueFixture(t, true)
	review := strings.Repeat("b", 64)
	var mu sync.Mutex
	mode := "ok"
	fakeWorker(t, mailbox, func(r rescuestage.Request) rescuestage.Response {
		mu.Lock()
		defer mu.Unlock()
		if mode == "held" {
			return rescuestage.Response{Held: true, Reason: rescuestage.ReasonClockSkew}
		}
		if mode == "held-plain" {
			return rescuestage.Response{Held: true}
		}
		rev := rescuestage.Review{JobID: r.JobID, BackupID: r.BackupID, CiphertextSHA256: r.CiphertextSHA256,
			DestinationID: "dest-01", Profile: r.Profile, ReviewSHA256: review}
		if r.Action == rescuestage.Preview {
			return rescuestage.Response{Review: &rev}
		}
		return rescuestage.Response{Outcome: &rescuestage.Outcome{Review: rev, State: "prepared", At: time.Now().UTC()}}
	})
	set := func(next string) { mu.Lock(); mode = next; mu.Unlock() }
	route := "/staged-archives/rescue-source/rescue-stage"
	post := func(body any, origin string) int {
		return inventoryRequest(t, h, http.MethodPost, route, body, origin, true).Code
	}
	preview := map[string]string{"action": "preview", "jobId": "job-01", "ciphertextSHA256": digest}
	if got := post(preview, "https://other.example.test"); got != http.StatusForbidden {
		t.Fatalf("foreign origin: %d", got)
	}
	if got := post(map[string]string{"action": "preview", "jobId": "BAD ID", "ciphertextSHA256": digest}, inventoryOrigin); got != http.StatusBadRequest {
		t.Fatalf("invalid request: %d", got)
	}
	if got := post(map[string]string{"action": "preview", "jobId": "job-01", "ciphertextSHA256": strings.Repeat("c", 64)}, inventoryOrigin); got != http.StatusConflict {
		t.Fatalf("wrong digest: %d", got)
	}
	if got := post(preview, inventoryOrigin); got != http.StatusOK {
		t.Fatalf("preview: %d", got)
	}
	job := inventoryRequest(t, h, http.MethodGet, route, nil, "", true)
	if job.Code != http.StatusOK || !strings.Contains(job.Body.String(), `"state":"reviewed"`) {
		t.Fatalf("job after preview: %d %s", job.Code, job.Body.String())
	}
	approve := map[string]string{"action": "approve", "jobId": "job-01", "ciphertextSHA256": digest, "reviewSha256": review}
	if got := post(approve, inventoryOrigin); got != http.StatusOK {
		t.Fatalf("approve: %d", got)
	}
	job = inventoryRequest(t, h, http.MethodGet, route, nil, "", true)
	if !strings.Contains(job.Body.String(), `"state":"prepared"`) || !strings.Contains(job.Body.String(), `"destinationId":"dest-01"`) {
		t.Fatalf("job after approve: %s", job.Body.String())
	}
	entries, err := e.archive.db.(*state.Store).History(t.Context(), 20)
	if err != nil {
		t.Fatal(err)
	}
	approved := false
	for _, entry := range entries {
		approved = approved || entry.Action == "rescue_stage_approved"
	}
	if !approved {
		t.Fatal("approval not recorded in Activity")
	}
	set("held")
	held := inventoryRequest(t, h, http.MethodPost, route, map[string]string{"action": "status", "jobId": "job-01", "ciphertextSHA256": digest, "reviewSha256": review}, inventoryOrigin, true)
	if held.Code != http.StatusConflict || !strings.Contains(held.Body.String(), rescuestage.ReasonClockSkew) {
		t.Fatalf("held: %d %s", held.Code, held.Body.String())
	}
	set("held-plain")
	if got := post(approve, inventoryOrigin); got != http.StatusConflict {
		t.Fatalf("held without reason: %d", got)
	}
	if got := inventoryRequest(t, h, http.MethodDelete, route, "{}", inventoryOrigin, true).Code; got == http.StatusOK {
		t.Fatal("abandon accepted a body")
	}
	if got := inventoryRequest(t, h, http.MethodDelete, "/staged-archives/BAD/rescue-stage", nil, inventoryOrigin, true).Code; got != http.StatusBadRequest {
		t.Fatalf("bad id abandon: %d", got)
	}
	if got := inventoryRequest(t, h, http.MethodDelete, route, nil, "https://other.example.test", true).Code; got != http.StatusForbidden {
		t.Fatalf("foreign abandon: %d", got)
	}
	if got := inventoryRequest(t, h, http.MethodDelete, route, nil, inventoryOrigin, true).Code; got != http.StatusOK {
		t.Fatalf("abandon: %d", got)
	}
	job = inventoryRequest(t, h, http.MethodGet, route, nil, "", true)
	if !strings.Contains(job.Body.String(), `"job":null`) {
		t.Fatalf("job after abandon: %s", job.Body.String())
	}
	if got := inventoryRequest(t, h, http.MethodGet, "/staged-archives/BAD/rescue-stage", nil, "", true).Code; got != http.StatusBadRequest {
		t.Fatalf("bad id status: %d", got)
	}
	// A mailbox that is no longer private makes the worker unavailable.
	if err := os.Chmod(mailbox, 0755); err != nil {
		t.Fatal(err)
	}
	if got := post(preview, inventoryOrigin); got != http.StatusServiceUnavailable {
		t.Fatalf("unavailable worker: %d", got)
	}
	if e.archive.rescueWorkerProfile() != "with-crowdsec" {
		t.Fatal("default profile")
	}
}

func TestRescueStagingRequiresEnrolledWorker(t *testing.T) {
	h, _, _, digest := rescueFixture(t, false)
	route := "/staged-archives/rescue-source/rescue-stage"
	for _, method := range []string{http.MethodPost, http.MethodGet, http.MethodDelete} {
		var body any
		if method == http.MethodPost {
			body = map[string]string{"action": "preview", "jobId": "job-01", "ciphertextSHA256": digest}
		}
		if got := inventoryRequest(t, h, method, route, body, inventoryOrigin, true).Code; got != http.StatusNotFound {
			t.Fatalf("%s without worker: %d", method, got)
		}
	}
}

func TestProblemWithReason(t *testing.T) {
	for _, reason := range []string{"", "clock_skew"} {
		rec := httptest.NewRecorder()
		problemWithReason(rec, http.StatusConflict, "held", reason)
		if rec.Code != http.StatusConflict || strings.Contains(rec.Body.String(), "reason") != (reason != "") {
			t.Fatalf("reason %q: %s", reason, rec.Body.String())
		}
	}
}
