package controller

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/hhftechnology/pangolin-backup-update/internal/notices"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func TestNotificationDraftAPIRedactsAndNeverSends(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(dir, "state.sqlite")
	db, err := state.Open(statePath)
	if err != nil {
		t.Fatal(err)
	}
	draft, err := notices.OpenNotificationDrafts(statePath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
		if err := draft.Close(); err != nil {
			t.Error(err)
		}
	})
	var disabled *notices.Webhook
	opts := InventoryOptions{NotificationDrafts: draft, NotificationTest: disabled.SendTest}
	makeHandler := func(opts InventoryOptions) http.Handler {
		t.Helper()
		h, err := WithSettings(fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("fixture")}},
			Overview{}, inventoryToken, inventoryOrigin, db, opts)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	const endpoint = "/api/v1/notification-setup"
	const secret = "synthetic-signed-fixture"
	const receiver = "https://receiver.example/fixture-only"
	payload := func(revision int) string {
		return `{"revision":` + strconv.Itoa(revision) + `,"endpoint":"` + receiver + `","pinnedIP":"1.1.1.1","preset":"slack","signingSecret":"` + secret + `"}`
	}
	h := makeHandler(opts)
	req := func(h http.Handler, method, path, origin, remote, body string, want int) string {
		t.Helper()
		r := httptest.NewRequest(method, inventoryOrigin+path, strings.NewReader(body))
		r.RemoteAddr = remote
		r.SetBasicAuth("operator", inventoryToken)
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		content := w.Body.String()
		if w.Code != want {
			t.Fatalf("%s %s: status %d, want %d", method, path, w.Code, want)
		}
		for _, value := range []string{secret, receiver, "1.1.1.1"} {
			if strings.Contains(content, value) {
				t.Fatal("notification API disclosed private draft input")
			}
		}
		return content
	}
	const private = "192.168.1.2:12345"
	const public = "8.8.8.8:12345"
	put := endpoint + "/draft"
	req(h, http.MethodPut, put, inventoryOrigin, public, payload(0), http.StatusForbidden)
	req(h, http.MethodPut, put, "https://other.example", private, payload(0), http.StatusForbidden)
	req(h, http.MethodPut, put, inventoryOrigin, private, `{}`, http.StatusBadRequest)
	if body := req(h, http.MethodGet, endpoint, "", private, "", http.StatusOK); !strings.Contains(body, `"draftAvailable":true`) || strings.Contains(body, `"savedDraft"`) {
		t.Fatal("unexpected empty draft setup state")
	}
	if body := req(h, http.MethodPut, put, inventoryOrigin, private, payload(0), http.StatusOK); !strings.Contains(body, `"revision":1`) || !strings.Contains(body, `"signed":true`) {
		t.Fatal("save did not return valid redacted metadata")
	}
	req(h, http.MethodPut, put, inventoryOrigin, private, payload(0), http.StatusConflict)
	if body := req(h, http.MethodGet, endpoint, "", private, "", http.StatusOK); !strings.Contains(body, `"savedDraft"`) || !strings.Contains(body, `"mode":"off"`) {
		t.Fatal("save enabled notifications or did not report a saved draft")
	}
	if body := req(h, http.MethodGet, endpoint, "", public, "", http.StatusOK); strings.Contains(body, `"savedDraft"`) {
		t.Fatal("non-private request exposed draft metadata")
	}
	opts.NotificationEnv = true
	locked := makeHandler(opts)
	req(locked, http.MethodPut, put, inventoryOrigin, private, payload(1), http.StatusConflict)
	if body := req(locked, http.MethodGet, endpoint, "", private, "", http.StatusOK); !strings.Contains(body, `"draftAvailable":false`) {
		t.Fatal("environment enrollment did not lock editing")
	}
	// A saved draft is not available to the notification sender and writes no Activity notice.
	if status := req(h, http.MethodPost, "/api/v1/notification-test", inventoryOrigin, private, "", http.StatusOK); !strings.Contains(status, `"outcome":"off"`) {
		t.Fatal("inactive draft allowed test delivery")
	}
	if rows, err := db.History(t.Context(), 10); err != nil || len(rows) != 0 {
		t.Fatalf("disabled draft wrote a delivery audit entry: count %d err %v", len(rows), err)
	}
}
