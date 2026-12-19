package controller

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
	"github.com/hhftechnology/pangolin-backup-update/internal/upstream"
)

func TestAutomaticReleaseCheckPersistsCooldownAndRedactedStatus(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "controller.sqlite")
	newStore := func() *state.Store {
		t.Helper()
		db, err := state.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		return db
	}
	db := newStore()
	defer func() {
		if db != nil {
			if err := db.Close(); err != nil {
				t.Error(err)
			}
		}
	}()
	now := time.Now().UTC().Truncate(time.Second)
	var calls int
	var upstreamErr error
	makeWorker := func(installed string) (*AutomaticUpdate, http.Handler) {
		t.Helper()
		worker, err := NewAutomaticUpdate(installed, db)
		if err != nil {
			t.Fatal(err)
		}
		var web fs.FS = fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("fixture")}}
		h, err := WithSettings(web, Overview{}, inventoryToken, inventoryOrigin, db, InventoryOptions{AutomaticUpdate: worker})
		if err != nil {
			t.Fatal(err)
		}
		if worker != nil {
			worker.shared.now = func() time.Time { return now }
			worker.shared.check = func(ctx context.Context, version string) (upstream.Report, error) {
				if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 6*time.Second {
					t.Fatal("automatic check lacked a bounded deadline")
				}
				calls++
				return upstream.Report{Installed: version, Tag: "v2.0.0", Latest: "2.0.0", Status: upstream.UpdateAvailable}, upstreamErr
			}
		}
		return worker, h
	}
	const endpoint = "/pangolin-update-status"
	run := func(worker *AutomaticUpdate) {
		t.Helper()
		if err := worker.runAttempt(t.Context(), now); err != nil {
			t.Fatal(err)
		}
	}
	read := func(handler http.Handler) automaticUpdateStatus {
		t.Helper()
		got := inventoryRequest(t, handler, http.MethodGet, endpoint, nil, "", true)
		if strings.Contains(got.Body.String(), "private upstream body") {
			t.Fatal("upstream failure detail leaked")
		}
		return assertDecoded[automaticUpdateStatus](t, got, http.StatusOK)
	}
	_, off := makeWorker("")
	if got := read(off); got.Enabled {
		t.Fatal("automatic checks not off by default")
	}
	worker, h := makeWorker("v1.0.0")
	assertStatus(t, inventoryRequest(t, h, http.MethodGet, endpoint, nil, "", false), http.StatusUnauthorized)
	if got := read(h); got.Outcome != "waiting" || got.Installed != "1.0.0" || calls != 0 {
		t.Fatalf("initial status = %+v, calls = %d", got, calls)
	}
	worker.shared.slot <- struct{}{}
	run(worker)
	<-worker.shared.slot
	if calls != 0 {
		t.Fatalf("made network request during existing manual request")
	}
	run(worker)
	got := read(h)
	if calls != 1 || got.Outcome != state.UpdateSucceeded || got.Comparison == nil ||
		got.Comparison.Stale || got.LastAttempt == nil || !got.LastAttempt.Equal(now) || got.Comparison.Tag != "v2.0.0" {
		t.Fatalf("first automatic result = %+v, calls = %d", got, calls)
	}
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, "/pangolin-update-check", map[string]string{"installed": "1.0.0"}, inventoryOrigin, true), http.StatusTooManyRequests)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = nil
	db = newStore()
	worker, h = makeWorker("1.0.0")
	now = now.Add(time.Hour)
	run(worker)
	if calls != 1 {
		t.Fatal("restart bypassed persisted cooldown")
	}
	changed, changedHandler := makeWorker("1.1.0")
	run(changed)
	if status := read(changedHandler); calls != 1 || status.Outcome != "waiting" ||
		status.EligibleAt == nil || status.Comparison != nil || status.LastAttempt != nil {
		t.Fatalf("new enrolled version reused old result or bypassed cooldown: %+v", status)
	}
	now = now.Add(23 * time.Hour)
	upstreamErr = upstream.ErrRateLimited
	run(worker)
	got = read(h)
	if calls != 2 || got.Outcome != state.UpdateRateLimited || got.Comparison == nil || !got.Comparison.Stale {
		t.Fatalf("rate-limited stale result = %+v, calls = %d", got, calls)
	}
	now = now.Add(24 * time.Hour)
	upstreamErr = errors.New("private upstream body")
	run(changed)
	got = read(changedHandler)
	if calls != 3 || got.Outcome != state.UpdateUnavailable || got.Comparison != nil {
		t.Fatalf("unavailable result after enrolling different version = %+v, calls = %d", got, calls)
	}
	// Simulate a process exiting between the reservation and the network result.
	now = now.Add(24 * time.Hour)
	reserved, err := db.ReserveAutomaticUpdate(t.Context(), "1.1.0", now)
	if err != nil || !reserved {
		t.Fatalf("could not simulate interrupted check: %v %v", reserved, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = nil
	db = newStore()
	changed, changedHandler = makeWorker("1.1.0")
	now = now.Add(time.Second)
	run(changed)
	if status := read(changedHandler); calls != 3 || status.Outcome != state.UpdatePending {
		t.Fatalf("interrupted attempt was retried or falsely confirmed: %+v", status)
	}
}
