package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func TestSettingsAPIWithSQLite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "controller.sqlite")
	store, err := state.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	}()
	defaults := Overview{
		Version: "dev", Project: "pangolin", BackupDirectory: "/data/backups",
	}
	const origin = "http://127.0.0.1:8088"
	h, err := WithSettings(files, defaults, secret, origin, store)
	if err != nil {
		t.Fatal(err)
	}
	request := func(h http.Handler, method, path, requestOrigin, media, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, origin+path, strings.NewReader(body))
		r.SetBasicAuth("operator", secret)
		if requestOrigin != "" {
			r.Header.Set("Origin", requestOrigin)
		}
		if media != "" {
			r.Header.Set("Content-Type", media)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	put := func(h http.Handler, requestOrigin, media, body string, want int) {
		t.Helper()
		w := request(h, "PUT", "/api/v1/settings", requestOrigin, media, body)
		if w.Code != want {
			t.Fatalf("status %d want %d: %s", w.Code, want, w.Body)
		}
	}
	count := func(want int) {
		t.Helper()
		w := request(h, "GET", "/api/v1/activity", "", "", "")
		var body struct{ Entries []state.Entry }
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if w.Code != 200 || len(body.Entries) != want || strings.Contains(w.Body.String(), "/data/next") {
			t.Fatalf("unexpected audit response: %d %s", w.Code, w.Body)
		}
	}
	overview := func(h http.Handler) Overview {
		t.Helper()
		w := request(h, "GET", "/api/v1/overview", "", "", "")
		var record Overview
		if err := json.Unmarshal(w.Body.Bytes(), &record); err != nil || w.Code != 200 {
			t.Fatalf("unexpected overview: %d %s", w.Code, w.Body)
		}
		return record
	}
	const body = `{"project":"pabu-lab","backupDirectory":"/data/next"}`
	count(0)
	if got := overview(h); got != defaults {
		t.Fatalf("defaults changed: %+v", got)
	}
	put(h, "https://different.example.test", "application/json", body, 403)
	put(h, "", "application/json", body, 403)
	put(h, origin, "text/plain", body, 415)
	put(h, origin, "application/json", body+" {}", 400)
	put(h, origin, "application/json", `{"project":"UPPER","backupDirectory":"/data/next"}`, 400)
	put(h, origin, "application/json", `{"project":"lab","backupDirectory":"/data/../next"}`, 400)
	put(h, origin, "application/json", `{"project":"lab","backupDirectory":"/\u0000next"}`, 400)
	put(h, origin, "application/json", `{"project":"lab","backupDirectory":"/data","secret":"`+strings.Repeat("x", 5000)+`"}`, 400)
	count(0)
	put(h, origin, "application/json", body, 428)
	const first = `{"project":"pabu-lab","backupDirectory":"/data/next","expected":{"project":"pangolin","backupDirectory":"/data/backups"}}`
	put(h, origin, "application/json", first, 200)
	count(1)
	if got := overview(h); got.Project != "pabu-lab" || got.BackupDirectory != "/data/next" {
		t.Fatalf("save lost: %+v", got)
	}
	put(h, origin, "application/json", first, 412)
	put(h, origin, "application/json", `{"project":"pabu-lab","backupDirectory":"/data/next","expected":{"project":"pabu-lab","backupDirectory":"/data/next"}}`, 200)
	count(1)
	locked := defaults
	locked.ProjectLocked = true
	lockedHandler, err := WithSettings(files, locked, secret, "", store)
	if err != nil {
		t.Fatal(err)
	}
	if got := overview(lockedHandler); got.Project != "pangolin" || !got.ProjectLocked {
		t.Fatalf("env did not win: %+v", got)
	}
	put(lockedHandler, origin, "application/json", `{"project":"pabu-lab","backupDirectory":"/data/next","expected":{"project":"pangolin","backupDirectory":"/data/next"}}`, 409)
	put(lockedHandler, origin, "application/json", `{"project":"pangolin","backupDirectory":"/data/next-2","expected":{"project":"pangolin","backupDirectory":"/data/next"}}`, 200)
	count(2)
	if got := overview(h); got.Project != "pabu-lab" || got.BackupDirectory != "/data/next-2" {
		t.Fatalf("env-locked write overwrote saved project: %+v", got)
	}
}

func TestOriginValidation(t *testing.T) {
	t.Parallel()
	for _, s := range []string{"https://backup.example.test", "http://127.0.0.1:8088", "http://[::1]:8088"} {
		if !ValidOrigin(s) {
			t.Errorf("valid origin rejected: %s", s)
		}
	}
	for _, s := range []string{"http://backup.example.test", "https://backup.example.test/q", "https://backup.example.test#", "https://user@backup.example.test", "//backup.example.test", "null"} {
		if ValidOrigin(s) {
			t.Errorf("invalid origin accepted: %s", s)
		}
	}
}

func TestTailnetHTTPSOriginBehindLocalProxy(t *testing.T) {
	db, err := state.Open(filepath.Join(t.TempDir(), "state", "controller.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	const origin = "https://controller.example.ts.net"
	h, err := WithSettings(files, Overview{Project: "pangolin", BackupDirectory: "/data/backups"}, secret, origin, db)
	if err != nil {
		t.Fatal(err)
	}
	const body = `{"project":"phone-rescue","backupDirectory":"/data/backups","expected":{"project":"pangolin","backupDirectory":"/data/backups"}}`
	for _, tc := range []struct {
		origin   string
		signedIn bool
		want     int
	}{
		{"https://unrelated.example.test", true, 403},
		{"http://127.0.0.1:8088", true, 403},
		{origin, false, 401},
		{origin, true, 200},
	} {
		req := httptest.NewRequest("PUT", "http://127.0.0.1:8088/api/v1/settings", strings.NewReader(body))
		req.Header.Set("Origin", tc.origin)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-Host", "controller.example.ts.net")
		req.Header.Set("X-Forwarded-Proto", "https")
		if tc.signedIn {
			req.SetBasicAuth("operator", secret)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != tc.want {
			t.Fatalf("origin %s, signedIn %t: want %d got %d", tc.origin, tc.signedIn, tc.want, w.Code)
		}
	}
}
