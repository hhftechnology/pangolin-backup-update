//go:build linux

package controller

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/hostssh"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func TestInventoryRejectsNoncanonicalIDsAndMalformedUpdates(t *testing.T) {
	f := newMigrationFlow(t)
	handler := f.h
	f.h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.RemoteAddr = "127.0.0.1:4567"
		handler.ServeHTTP(w, r)
	})
	for _, tc := range []struct{ method, path string }{
		{"PUT", "/hosts/01"}, {"PUT", "/domains/01"}, {"DELETE", "/domains/01"},
		{"POST", "/hosts/01/preflight"}, {"POST", "/hosts/01/prerequisites"},
		{"POST", "/domains/01/check"}, {"POST", "/domains/01/provider-check"},
		{"GET", "/managed-migration/01"}, {"POST", "/managed-migration/01"},
		{"GET", "/rehearsal-draft/migration-gate/01"},
	} {
		assertStatus(t, inventoryRequest(t, f.h, tc.method, tc.path, nil, inventoryOrigin, true), 404)
	}
	for _, path := range []string{"/domains", "/hosts/1/prerequisites", "/managed-migration/1", "/updates/apply"} {
		assertStatus(t, inventoryRequest(t, f.h, "POST", path, "{", inventoryOrigin, true), 400)
	}
	assertStatus(t, inventoryRequest(t, f.h, "POST", "/managed-migration/2", map[string]any{}, inventoryOrigin, true), 409)
	r := httptest.NewRequest("POST", inventoryOrigin+"/api/v1/domains", strings.NewReader("{}"))
	r.SetBasicAuth("operator", inventoryToken)
	r.Header.Set("Origin", inventoryOrigin)
	r.Header.Set("Content-Type", "text/plain")
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	assertStatus(t, w, 415)
	f.gate(t)
}

func TestLoopbackNotificationRequiresMatchingScheme(t *testing.T) {
	h, e := inventoryFixture(t, InventoryOptions{})
	assertStatus(t, inventoryRequest(t, h, "POST", "/notification-test", "{}", inventoryOrigin, true), 400)
	e.settings.origin = ""
	for _, host := range []string{"localhost", "[::1]"} {
		r := httptest.NewRequest("POST", "https://"+host+"/", nil)
		r.Header.Set("Origin", "https://"+host)
		if !e.settings.acceptsMutation(r) {
			t.Errorf("loopback origin rejected for %s", host)
		}
		r.Header.Set("Origin", "http://"+host)
		if e.settings.acceptsMutation(r) {
			t.Errorf("accepted a scheme mismatch for %s", host)
		}
	}
}

type emptyInventory struct {
	inventoryStore
	err error
}

func (s emptyInventory) Hosts(context.Context) ([]state.Host, error) { return nil, nil }

func (s emptyInventory) Domains(context.Context) ([]state.Domain, error) { return nil, s.err }

func (s emptyInventory) PutHost(context.Context, state.Host) (state.Host, error) {
	return state.Host{}, s.err
}

func TestInventoryListAndWriteFailures(t *testing.T) {
	h, e := inventoryFixture(t, InventoryOptions{})
	store := e.db
	e.db = emptyInventory{inventoryStore: store}
	for _, name := range []string{"hosts", "domains"} {
		r := inventoryRequest(t, h, "GET", "/"+name, nil, "", true)
		assertStatus(t, r, 200)
		if !strings.Contains(r.Body.String(), `"`+name+`":[]`) {
			t.Fatal(r.Body)
		}
	}
	for _, tc := range []struct {
		err    error
		status int
	}{{state.ErrInventoryInvalid, 400}, {state.ErrInventoryLimit, 409}} {
		e.db = emptyInventory{store, tc.err}
		assertStatus(t, inventoryRequest(t, h, "POST", "/hosts", fixtureHost(), inventoryOrigin, true), tc.status)
		assertStatus(t, inventoryRequest(t, h, "GET", "/export-inventory", nil, "", true), tc.status)
	}
	for _, opt := range []InventoryOptions{{SSHSecretDirectory: "relative"}, {DNSReadEnrollmentsJSON: "{"}, {StageArchive: StageArchiveOptions{ID: "incomplete"}}} {
		if _, err := makeInventory(e.settings, store, opt); err == nil {
			t.Fatal("invalid inventory configuration accepted")
		}
	}
}

func TestEnrolledPreflightRechecksProjectAndHost(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "lab_key"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	h, e := inventoryFixture(t, InventoryOptions{EnrollmentsJSON: fixtureEnrollment, SSHSecretDirectory: dir})
	p := fixtureHost()
	p.IP, p.CredentialRef = "100.64.7.90", "lab_key"
	assertStatus(t, inventoryRequest(t, h, "POST", "/hosts", p, inventoryOrigin, true), 201)
	store, settings := e.db, e.settings.db
	e.preflight = func(context.Context, hostssh.Config) (hostssh.Report, error) {
		return hostssh.Report{Version: 1, Project: "pangolin"}, nil
	}
	check := func(status int) {
		t.Helper()
		assertStatus(t, inventoryRequest(t, h, "POST", "/hosts/1/preflight", nil, inventoryOrigin, true), status)
	}
	for _, n := range []int{1, 2} {
		e.settings.db = &gateSettings{SettingsStore: settings, fail: n}
		check(503)
	}
	e.settings.db = settings
	e.preflight = func(context.Context, hostssh.Config) (hostssh.Report, error) {
		e.db = alteredInventory{inventoryStore: store, host: func(h state.Host) (state.Host, error) { return h, state.ErrInventoryMissing }}
		return hostssh.Report{Version: 1, Project: "pangolin"}, nil
	}
	check(404)
	if len(e.sshSlot) != 0 {
		t.Fatal("preflight slot leaked")
	}
}

type disconnectedResponse struct {
	*httptest.ResponseRecorder
	writes int
}

func (w *disconnectedResponse) Write([]byte) (int, error) { w.writes++; return 0, io.ErrClosedPipe }

func TestResponseFailureDoesNotAppendAnotherPayload(t *testing.T) {
	w := httptest.NewRecorder()
	respondJSON(w, 200, make(chan int))
	assertStatus(t, w, 500)
	closed := &disconnectedResponse{ResponseRecorder: httptest.NewRecorder()}
	respondJSON(closed, http.StatusCreated, fixtureHost())
	if closed.Code != 201 || closed.writes != 1 {
		t.Fatal("attempted to send a second response after disconnect")
	}
}
