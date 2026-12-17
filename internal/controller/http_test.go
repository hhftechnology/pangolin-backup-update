package controller

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

const secret = "test-only-operator-credential-at-least-32-bytes"

var files = fstest.MapFS{
	"index.html":     {Data: []byte("<title>Pangolin Backup</title>")},
	"logo.svg":       {Data: []byte("<svg xmlns=\"http://www.w3.org/2000/svg\"></svg>")},
	"assets/main.js": {Data: []byte("console.log('ready');")},
}

func TestHandler(t *testing.T) {
	t.Parallel()
	want := Overview{Version: "dev", Project: "pangolin", BackupDirectory: "/data/backups"}
	h, err := Handler(files, want, secret)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, method, path, user, password, accept string
		status                                     int
	}{
		{"private UI", "GET", "/", "", "", "", 401},
		{"private API", "GET", "/api/v1/overview", "", "", "", 401},
		{"private logo", "GET", "/logo.svg", "", "", "", 401},
		{"private JS", "GET", "/assets/main.js", "", "", "", 401},
		{"invalid password", "GET", "/", "operator", "wrong", "", 401},
		{"invalid user", "GET", "/", "root", secret, "", 401},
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
	for _, value := range []string{"", "too short", secret + "\n", strings.Repeat("x", 257)} {
		if _, err := Handler(files, Overview{}, value); err == nil {
			t.Fatal("invalid credential accepted")
		}
	}
	if _, err := Handler(fstest.MapFS{}, Overview{}, secret); err == nil {
		t.Fatal("missing UI build accepted")
	}
}
