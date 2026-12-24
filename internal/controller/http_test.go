package controller

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

const secret = "test-only-operator-credential-at-least-32-bytes"

var files = fstest.MapFS{
	"index.html":     {Data: []byte("<title>Pangolin Backup</title>")},
	"logo.svg":       {Data: []byte("<svg xmlns=\"http://www.w3.org/2000/svg\"></svg>")},
	"assets/main.js": {Data: []byte("console.log('ready');")},
}

func testHTTPState(t *testing.T) *state.Store {
	t.Helper()
	store, err := state.Open(filepath.Join(t.TempDir(), "private", "controller.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	return store
}

func TestHandler(t *testing.T) {
	t.Parallel()
	want := Overview{Version: "dev", Project: "pangolin", BackupDirectory: "/data/backups"}
	h, err := WithSettings(files, want, secret, "", testHTTPState(t))
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, method, path, user, password, accept string
		status                                     int
	}{
		{"public sign-in page", "GET", "/", "", "", "text/html", 200},
		{"private API", "GET", "/api/v1/overview", "", "", "application/json", 401},
		{"private session", "GET", "/api/v1/session", "", "", "application/json", 401},
		{"public logo", "GET", "/logo.svg", "", "", "image/svg+xml", 200},
		{"public JS", "GET", "/assets/main.js", "", "", "", 200},
		{"invalid password", "GET", "/api/v1/overview", "operator", "wrong", "application/json", 401},
		{"invalid user", "GET", "/api/v1/activity", "root", secret, "application/json", 401},
		{"overview", "GET", "/api/v1/overview", "operator", secret, "application/json", 200},
		{"document", "GET", "/", "operator", secret, "text/html", 200},
		{"guide deep link", "GET", "/guide", "operator", secret, "text/html", 200},
		{"brand logo", "GET", "/logo.svg", "operator", secret, "image/svg+xml", 200},
		{"bundle", "GET", "/assets/main.js", "operator", secret, "", 200},
		{"asset miss", "GET", "/assets/not-found.js", "operator", secret, "", 404},
		{"no directory listing", "GET", "/assets/", "operator", secret, "", 404},
		{"no mutation", "POST", "/api/v1/overview", "operator", secret, "", 405},
		{"unknown API", "GET", "/api/v1/unknown", "operator", secret, "", 404},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			if tc.user != "" {
				req.SetBasicAuth(tc.user, tc.password)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != tc.status {
				t.Fatalf("status %d, want %d: %s", w.Code, tc.status, w.Body)
			}
			if !strings.HasPrefix(w.Header().Get("Content-Type"), tc.accept) {
				t.Fatalf("content type %s", w.Header().Get("Content-Type"))
			}
			if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("X-Frame-Options") != "DENY" {
				t.Fatal("missing private response headers")
			}
			if strings.Contains(w.Body.String(), secret) {
				t.Fatal("credential echoed")
			}
			if tc.name == "overview" {
				var got Overview
				if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got != want {
					t.Fatalf("overview %+v: %v", got, err)
				}
			}
		})
	}
}

func TestRejectInvalidStartup(t *testing.T) {
	t.Parallel()
	store := testHTTPState(t)
	for _, value := range []string{"", "too short", secret + "\n", strings.Repeat("x", 257)} {
		if _, err := WithSettings(files, Overview{}, value, "", store); err == nil {
			t.Fatal("invalid credential accepted")
		}
	}
	if _, err := WithSettings(fstest.MapFS{}, Overview{}, secret, "", store); err == nil {
		t.Fatal("missing UI build accepted")
	}
}
