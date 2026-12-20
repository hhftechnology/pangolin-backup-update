package controller

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
	"github.com/hhftechnology/pangolin-backup-update/internal/upstream"
)

func stubControllerRelease(t *testing.T, result upstream.ControllerRelease) *atomic.Int32 {
	t.Helper()
	calls := new(atomic.Int32)
	old := checkControllerRelease
	checkControllerRelease = func(_ context.Context, installed string) upstream.ControllerRelease {
		calls.Add(1)
		result.Installed = installed
		return result
	}
	t.Cleanup(func() { checkControllerRelease = old })
	return calls
}

func TestControllerReleaseCache(t *testing.T) {
	calls := stubControllerRelease(t, upstream.ControllerRelease{Status: upstream.UpdateAvailable, Latest: "1.1.0", Tag: "v1.1.0"})
	var cache controllerReleaseCache
	start := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	first := cache.read(t.Context(), "1.0.0", start)
	if first.Status != upstream.UpdateAvailable || first.Latest != "1.1.0" || first.CheckedAt != "2026-12-19T12:00:00Z" {
		t.Fatalf("first read = %#v", first)
	}
	cache.read(t.Context(), "1.0.0", start.Add(time.Hour))
	if calls.Load() != 1 {
		t.Fatalf("a fresh answer was not reused: %d calls", calls.Load())
	}
	cache.read(t.Context(), "1.0.0", start.Add(controllerReleaseFresh))
	if calls.Load() != 2 {
		t.Fatalf("a stale answer was not refreshed: %d calls", calls.Load())
	}
}

func TestControllerReleaseRetriesSoonerAfterFailure(t *testing.T) {
	calls := stubControllerRelease(t, upstream.ControllerRelease{Status: upstream.Unavailable})
	var cache controllerReleaseCache
	start := time.Now()
	cache.read(t.Context(), "1.0.0", start)
	cache.read(t.Context(), "1.0.0", start.Add(controllerReleaseRetry-time.Second))
	cache.read(t.Context(), "1.0.0", start.Add(controllerReleaseRetry))
	if calls.Load() != 2 {
		t.Fatalf("failed check retried %d times, want 2", calls.Load()-1)
	}
}

func TestControllerReleaseEndpoint(t *testing.T) {
	calls := stubControllerRelease(t, upstream.ControllerRelease{Status: upstream.Development, Latest: "1.1.0", Tag: "v1.1.0",
		ReleaseURL: "https://github.com/hhftechnology/pangolin-backup-update/releases/tag/v1.1.0"})
	for _, off := range []bool{false, true} {
		store, err := state.Open(filepath.Join(t.TempDir(), "state", "controller.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		const origin = "http://127.0.0.1:8088"
		h, err := WithSettings(files, Overview{Version: "dev-1e7ff3b76703", Project: "pangolin", BackupDirectory: "/data/backups"},
			secret, origin, store, InventoryOptions{DisableControllerReleaseCheck: off})
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("GET", origin+"/api/v1/controller-release", nil)
		r.SetBasicAuth("operator", secret)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var got controllerReleaseReply
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != 200 {
			t.Fatalf("controller release reply %d %s: %v", w.Code, w.Body, err)
		}
		if off {
			if got.Status != "off" || got.Installed != "dev-1e7ff3b76703" || calls.Load() != 1 {
				t.Fatalf("disabled check = %#v after %d calls", got, calls.Load())
			}
			continue
		}
		if got.Status != upstream.Development || got.Latest != "1.1.0" || got.Installed != "dev-1e7ff3b76703" || got.CheckedAt == "" {
			t.Fatalf("controller release = %#v", got)
		}
	}
}
