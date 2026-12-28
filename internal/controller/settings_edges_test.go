package controller

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

// failingSettings refuses saves, like a store that lost its disk.
type failingSettings struct {
	*state.Store
	err error
}

func (f failingSettings) PutIfUnchanged(context.Context, state.Settings, state.Settings) (bool, error) {
	return false, f.err
}

func settingsRequest(t *testing.T, h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, "http://127.0.0.1:8080"+path, strings.NewReader(body))
	r.Header.Set("Origin", "http://127.0.0.1:8080")
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	r.SetBasicAuth("operator", secret)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestSettingsSaveFailures(t *testing.T) {
	defaults := Overview{Version: "dev", Project: "pangolin", BackupDirectory: "/data/backups"}
	body := `{"project":"renamed","backupDirectory":"/data/backups","expected":{"project":"pangolin","backupDirectory":"/data/backups"}}`
	for name, c := range map[string]struct {
		err    error
		status int
	}{
		"changed meanwhile": {state.ErrSettingsChanged, http.StatusPreconditionFailed},
		"disk failure":      {errors.New("disk I/O error"), http.StatusServiceUnavailable},
	} {
		h, err := WithSettings(files, defaults, secret, "", failingSettings{testHTTPState(t), c.err})
		if err != nil {
			t.Fatal(err)
		}
		if rec := settingsRequest(t, h, http.MethodPut, "/api/v1/settings", body); rec.Code != c.status {
			t.Errorf("%s: answered %d: %s", name, rec.Code, rec.Body)
		}
	}
}

func TestActivityAndTestNotificationEdges(t *testing.T) {
	db := testHTTPState(t)
	h, err := WithSettings(files, Overview{Project: "pangolin", BackupDirectory: "/data/backups"}, secret, "", db)
	if err != nil {
		t.Fatal(err)
	}
	if rec := settingsRequest(t, h, http.MethodPost, "/api/v1/notification-test", ""); rec.Code != http.StatusNotFound {
		t.Errorf("test without a receiver answered %d", rec.Code)
	}
	r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/notification-test", nil)
	r.Header.Set("Origin", "https://elsewhere.example")
	r.SetBasicAuth("operator", secret)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Errorf("cross-origin test answered %d", w.Code)
	}
	if rec := settingsRequest(t, h, http.MethodGet, "/api/v1/activity?action=backup_sealed", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"entries":[]`) {
		t.Errorf("empty filtered activity: %d %s", rec.Code, rec.Body)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/v1/activity?action=backup_sealed", "/api/v1/activity"} {
		if rec := settingsRequest(t, h, http.MethodGet, path, ""); rec.Code != http.StatusServiceUnavailable {
			t.Errorf("%s on a closed store answered %d", path, rec.Code)
		}
	}
}

func TestLoopbackOrigins(t *testing.T) {
	for origin, want := range map[string]bool{
		"http://localhost:8080":       true,
		"http://[::1]:8080":           true,
		"http://[::1]":                true,
		"http://[::ffff:7f00:1]":      true,
		"http://[::ffff:7f00:1]:8088": true,
		"http://[::ffff:a00:1]":       false,
		"http://127.0.0.1":            true,
		"http://10.0.0.1":             false,
		"https://pabu.example":        true,
		"https://pabu.example/":       false,
		"https://user@pabu.test":      false,
	} {
		if got := ValidOrigin(origin); got != want {
			t.Errorf("ValidOrigin(%q) = %t", origin, got)
		}
	}
}
