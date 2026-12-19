package controller

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/upstream"
)

func TestUpdateCheck(t *testing.T) {
	e := newUpdateCheck(func(r *http.Request) bool { return r.Header.Get("Origin") == "https://controller.example" })
	now := time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC)
	e.now = func() time.Time { return now }
	var calls int
	var unavailable bool
	e.check = func(_ context.Context, v string) (upstream.Report, error) {
		calls++
		if unavailable {
			return upstream.Report{}, errors.New("private upstream response")
		}
		return upstream.Report{Installed: v, Latest: "2.0.0", Status: upstream.UpdateAvailable}, nil
	}
	run := func(origin, payload string, wantCode int, state string) updateResult {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/pangolin-update-check", strings.NewReader(payload))
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		e.serveHTTP(w, r)
		if w.Code != wantCode || strings.Contains(w.Body.String(), "private upstream") {
			t.Fatalf("status=%d body=%s; want status=%d and no private response", w.Code, w.Body, wantCode)
		}
		var result updateResult
		if state != "" {
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if result.State != state {
				t.Fatalf("state=%s want %s", result.State, state)
			}
		}
		return result
	}

	const origin = "https://controller.example"
	run("", `{"installed":"1.0.0"}`, 403, "")
	run(origin, `{"installed":"latest"}`, 200, "unknown")
	run(origin, `{"installed":"1.0.0","url":"https://other.example"}`, 400, "")
	if calls != 0 {
		t.Fatalf("invalid requests touched upstream: %d", calls)
	}
	const previousVersion = `{"installed":"v1.0.0"}`
	fresh := run(origin, previousVersion, 200, "fresh")
	if fresh.Report == nil || fresh.Report.Installed != "1.0.0" || fresh.CheckedAt == nil || !fresh.CheckedAt.Equal(now) {
		t.Fatalf("bad result: %#v", fresh)
	}
	run(origin, previousVersion, 200, "fresh")
	run(origin, `{"installed":"1.1.0"}`, 429, "")
	if calls != 1 {
		t.Fatalf("cooldown called upstream %d times", calls)
	}
	unavailable = true
	now = now.Add(time.Minute)
	stale := run(origin, previousVersion, 200, "stale")
	if stale.Report == nil || stale.CheckedAt == nil || !stale.CheckedAt.Equal(*fresh.CheckedAt) {
		t.Fatalf("stale observation was replaced: %#v", stale)
	}
	now = now.Add(time.Minute)
	if other := run(origin, `{"installed":"1.1.0"}`, 200, "error"); other.Report != nil {
		t.Fatal("reused observation for a different installed version")
	}
	now = now.Add(25 * time.Hour)
	if expired := run(origin, previousVersion, 200, "error"); expired.Report != nil {
		t.Fatal("reused expired observation")
	}
}
