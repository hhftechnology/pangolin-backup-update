package controller

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func TestNotificationSetupReview(t *testing.T) {
	db, err := state.Open(filepath.Join(t.TempDir(), "private", "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	const statusPath = "/api/v1/notification-setup"
	const reviewPath = statusPath + "/review"
	const candidate = `{"endpoint":"https://receiver.example/private-path","pinnedIP":"1.1.1.1","preset":"slack"}`
	const privateClient = "100.101.102.103:12345"

	makeHandler := func(t *testing.T, opts InventoryOptions) http.Handler {
		t.Helper()
		h, err := WithSettings(fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("fixture")}},
			Overview{}, inventoryToken, inventoryOrigin, db, opts)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	request := func(h http.Handler, method, path, origin, remote, forwarded, body string, auth bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, inventoryOrigin+path, strings.NewReader(body))
		r.RemoteAddr = remote
		if auth {
			r.SetBasicAuth("operator", inventoryToken)
		}
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/json")
		if forwarded != "" {
			r.Header.Set("X-Forwarded-For", forwarded)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	open := makeHandler(t, InventoryOptions{})
	if w := request(open, "GET", statusPath, "", privateClient, "", "", true); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"reviewAvailable":true`) {
		t.Fatalf("unexpected setup status: %d %s", w.Code, w.Body.String())
	}
	if w := request(open, "POST", reviewPath, inventoryOrigin, privateClient, "", candidate, true); w.Code != http.StatusOK ||
		!strings.Contains(w.Body.String(), `"pinnedIPFamily":"ipv4"`) || strings.Contains(w.Body.String(), "private-path") ||
		strings.Contains(w.Body.String(), "1.1.1.1") {
		t.Fatalf("unexpected review result: %d %s", w.Code, w.Body.String())
	}
	if rows, err := db.History(t.Context(), 10); err != nil || len(rows) != 0 {
		t.Fatalf("review unexpectedly wrote audit entries: count %d, err %v", len(rows), err)
	}

	proxied := makeHandler(t, InventoryOptions{TrustedProxies: []netip.Prefix{netip.MustParsePrefix("10.0.0.2/32")}})
	for _, tc := range []struct {
		name, origin, remote, forwarded, payload string
		handler                                  http.Handler
		auth                                     bool
		want                                     int
	}{
		{"auth required", inventoryOrigin, privateClient, "", candidate, open, false, http.StatusUnauthorized},
		{"cross origin", "https://other.example", privateClient, "", candidate, open, true, http.StatusForbidden},
		{"origin with a path", inventoryOrigin + "/unexpected", privateClient, "", candidate, open, true, http.StatusForbidden},
		{"public client", inventoryOrigin, "8.8.8.8:12345", "100.101.102.103", candidate, open, true, http.StatusForbidden},
		{"trusted proxy missing client", inventoryOrigin, "10.0.0.2:12345", "", candidate, proxied, true, http.StatusForbidden},
		{"trusted proxy public client", inventoryOrigin, "10.0.0.2:12345", "8.8.8.8", candidate, proxied, true, http.StatusForbidden},
		{"trusted proxy private client", inventoryOrigin, "10.0.0.2:12345", "100.101.102.103", candidate, proxied, true, http.StatusOK},
		// 16 forged private hops before the proxy's real public entry: a
		// 17-hop chain under 512 bytes must not resolve to the proxy.
		{"trusted proxy over-long chain", inventoryOrigin, "10.0.0.2:12345", strings.Repeat("10.0.0.2, ", 16) + "8.8.8.8", candidate, proxied, true, http.StatusForbidden},
		{"private receiver", inventoryOrigin, privateClient, "", strings.Replace(candidate, "1.1.1.1", "127.0.0.1", 1), open, true, http.StatusBadRequest},
		{"plain HTTP receiver", inventoryOrigin, privateClient, "", strings.Replace(candidate, "https://receiver", "http://receiver", 1), open, true, http.StatusBadRequest},
		{"no secret field", inventoryOrigin, privateClient, "", `{"signingSecret":"synthetic"}`, open, true, http.StatusBadRequest},
		{"read only", inventoryOrigin, privateClient, "", candidate, makeHandler(t, InventoryOptions{ReadOnly: true}), true, http.StatusForbidden},
		{"env locked", inventoryOrigin, privateClient, "", candidate, makeHandler(t, InventoryOptions{NotificationEnv: true}), true, http.StatusConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := request(tc.handler, "POST", reviewPath, tc.origin, tc.remote, tc.forwarded, tc.payload, tc.auth)
			if w.Code != tc.want || strings.Contains(w.Body.String(), "synthetic") {
				t.Fatalf("expected %d and redacted response: got %d", tc.want, w.Code)
			}
		})
	}
}
