package controller

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func TestV17OperationalEndpointsAndGuards(t *testing.T) {
	t.Parallel()
	db := testHTTPState(t)
	draining := NewDrainGate()
	h, err := WithSettings(files, Overview{Version: "dev", Project: "pangolin", BackupDirectory: "/data/backups"}, secret, "http://127.0.0.1:8080", db, InventoryOptions{
		Draining:        draining,
		EnrollmentsJSON: `{"lab_key":{"address":"100.64.7.90:22","sshUser":"pabu","hostKeyFingerprint":"SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}}`,
		NotificationTest: func(_ context.Context) state.WebhookStatus {
			return state.WebhookStatus{Outcome: "delivered", Event: "webhook_test", EventAt: "2026-12-18T12:00:00Z"}
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	req := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Host = "127.0.0.1:8080"
		r.SetBasicAuth("operator", secret)
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		if method != http.MethodGet && method != http.MethodHead {
			r.Header.Set("Origin", "http://127.0.0.1:8080")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	// Unauthenticated liveness /healthz returns 200 normally and 503 when draining.
	anon := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	aw := httptest.NewRecorder()
	h.ServeHTTP(aw, anon)
	if aw.Code != http.StatusOK || !strings.Contains(aw.Body.String(), `"ok":true`) {
		t.Fatalf("unexpected /healthz response: %d %s", aw.Code, aw.Body.String())
	}

	// Session, theme-init.js, health readiness, and logout.
	if w := req(http.MethodGet, "/theme-init.js", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "pabu.theme") {
		t.Fatalf("unexpected /theme-init.js response: %d", w.Code)
	}
	if w := req(http.MethodGet, "/api/v1/session", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"authenticated":true`) {
		t.Fatalf("unexpected /api/v1/session response: %d %s", w.Code, w.Body.String())
	}
	if w := req(http.MethodGet, "/api/v1/health", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"ok":true`) {
		t.Fatalf("unexpected /api/v1/health response: %d %s", w.Code, w.Body.String())
	}
	if w := req(http.MethodPost, "/api/v1/notification-test", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"outcome":"delivered"`) {
		t.Fatalf("unexpected /api/v1/notification-test response: %d %s", w.Code, w.Body.String())
	}
	// A Basic password cannot be revoked, and sign out says so instead of claiming it.
	if w := req(http.MethodPost, "/api/v1/logout", ""); w.Code != http.StatusOK || w.Header().Get("Clear-Site-Data") != `"cache"` ||
		!strings.Contains(w.Body.String(), `"revoked":false`) || w.Header().Get("WWW-Authenticate") != "" {
		t.Fatalf("unexpected /api/v1/logout response: %d %q", w.Code, w.Header().Get("Clear-Site-Data"))
	}

	// Host creation + optimistic revision 409 conflict + inventory export + activity pagination.
	createHost := req(http.MethodPost, "/api/v1/hosts", `{"name":"Source VPS","role":"source","ip":"100.64.7.90","sshPort":22,"sshUser":"pabu","hostKeyFingerprint":"SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA","credentialRef":"lab_key"}`)
	if createHost.Code != http.StatusCreated {
		t.Fatalf("create host failed: %d %s", createHost.Code, createHost.Body.String())
	}
	var host struct {
		ID       int64 `json:"id"`
		Revision int64 `json:"revision"`
	}
	if err := json.Unmarshal(createHost.Body.Bytes(), &host); err != nil || host.Revision < 1 {
		t.Fatalf("expected revision on created host, got %s (%v)", createHost.Body.String(), err)
	}
	staleUpdate := req(http.MethodPut, "/api/v1/hosts/1", `{"name":"Source VPS 2","role":"source","ip":"100.64.7.90","sshPort":22,"sshUser":"pabu","hostKeyFingerprint":"SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA","credentialRef":"lab_key","expectedRevision":999}`)
	if staleUpdate.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on stale expectedRevision, got %d %s", staleUpdate.Code, staleUpdate.Body.String())
	}
	if w := req(http.MethodGet, "/api/v1/export-inventory", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"hosts"`) {
		t.Fatalf("unexpected /api/v1/export-inventory response: %d %s", w.Code, w.Body.String())
	}
	if w := req(http.MethodGet, "/api/v1/activity?action=host_added&limit=1", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"host_added"`) {
		t.Fatalf("unexpected filtered /api/v1/activity response: %d %s", w.Code, w.Body.String())
	}

	// Drain gate flips /healthz to 503 and rejects mutations with 503 Retry-After: 5.
	draining.Store(true)
	dw := httptest.NewRecorder()
	h.ServeHTTP(dw, anon)
	if dw.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 from /healthz when draining, got %d", dw.Code)
	}
	if w := req(http.MethodPost, "/api/v1/hosts", `{}`); w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") != "5" {
		t.Fatalf("expected 503 during drain on POST, got %d %s", w.Code, w.Body.String())
	}
}

func TestReadOnlyModeBlocksMutations(t *testing.T) {
	t.Parallel()
	db := testHTTPState(t)
	h, err := WithSettings(files, Overview{Version: "dev", Project: "pangolin", BackupDirectory: "/data/backups"}, secret, "http://127.0.0.1:8080", db, InventoryOptions{
		ReadOnly: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPut, "/api/v1/settings", strings.NewReader(`{"project":"pangolin2","backupDirectory":"/data/b2","expectedProject":"pangolin","expectedBackupDirectory":"/data/backups"}`))
	r.Host = "127.0.0.1:8080"
	r.Header.Set("Origin", "http://127.0.0.1:8080")
	r.Header.Set("Content-Type", "application/json")
	r.SetBasicAuth("operator", secret)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "read-only") {
		t.Fatalf("expected 403 read-only error, got %d %s", w.Code, w.Body.String())
	}
}
