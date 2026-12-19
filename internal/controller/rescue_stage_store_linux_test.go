//go:build linux

package controller

import (
	"net/http"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

// Rescue staging routes say so when saved job state cannot be read, instead
// of reporting that no job exists.
func TestRescueStagingReportsUnreadableState(t *testing.T) {
	h, e, _, digest := rescueFixture(t, true)
	if err := e.db.(*state.Store).Close(); err != nil {
		t.Fatal(err)
	}
	route := "/staged-archives/rescue-source/rescue-stage"
	assertStatus(t, inventoryRequest(t, h, http.MethodGet, route, nil, "", true), http.StatusServiceUnavailable)
	assertStatus(t, inventoryRequest(t, h, http.MethodDelete, route, nil, inventoryOrigin, true), http.StatusServiceUnavailable)
	body := map[string]string{"action": "preview", "jobId": "job-1", "ciphertextSHA256": digest}
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, route, body, inventoryOrigin, true), http.StatusServiceUnavailable)
	assertStatus(t, inventoryRequest(t, h, http.MethodGet, "/staged-archives/Bad/rescue-stage", nil, "", true), http.StatusBadRequest)
	assertStatus(t, inventoryRequest(t, h, http.MethodDelete, "/staged-archives/Bad/rescue-stage", nil, inventoryOrigin, true), http.StatusBadRequest)
}
