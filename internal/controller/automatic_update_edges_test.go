package controller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestAutomaticUpdateEdges(t *testing.T) {
	var none *AutomaticUpdate
	none.Run(t.Context()) // A disabled checker does nothing.
	db := testHTTPState(t)
	a, err := NewAutomaticUpdate("1.28.3", db)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.runAttempt(t.Context(), time.Now()); err == nil {
		t.Error("ran without being attached to the controller")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	done := make(chan struct{})
	go func() { a.Run(ctx); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("a stopped controller kept the release checker running")
	}
	for tag, comparison := range map[string]string{
		"not-a-version": "current",
		"1.28.4":        "something-else",
	} {
		if validReleaseComparison(tag, comparison) {
			t.Errorf("accepted %s / %s", tag, comparison)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	a.status(rec, httptest.NewRequest(http.MethodGet, "/api/v1/pangolin-update-status", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("status with a closed store answered %d", rec.Code)
	}
	if _, err := NewAutomaticUpdate("latest", db); err == nil {
		t.Error("accepted an unpinned installed version")
	}
}
