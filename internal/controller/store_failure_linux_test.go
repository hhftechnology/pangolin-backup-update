//go:build linux

package controller

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

// When the controller database stops answering, every route that reads or
// writes saved state must say so instead of answering as if nothing were
// saved, and must not leak the database error text.
func TestRoutesReportUnavailableState(t *testing.T) {
	f := newMigrationFlow(t)
	db, ok := f.e.db.(*state.Store)
	if !ok {
		t.Fatalf("fixture store is %T", f.e.db)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	host, rev := f.src.ID, f.src.Revision
	routes := []struct {
		method, path string
		body         any
	}{
		{"GET", "/hosts", nil},
		{"POST", "/hosts", fixtureHost()},
		{"PUT", fmt.Sprintf("/hosts/%d", host), fixtureHost()},
		{"DELETE", fmt.Sprintf("/hosts/%d?revision=%d", host, rev), nil},
		{"POST", fmt.Sprintf("/hosts/%d/preflight", host), nil},
		{"POST", fmt.Sprintf("/hosts/%d/prerequisites", host), nil},
		{"GET", "/domains", nil},
		{"POST", "/domains", domainPayload{Name: "new.example.org", HostID: host, RecordType: "A", Provider: "cloudflare", ZoneID: strings.Repeat("a", 32), ExpectedIP: f.src.IP}},
		{"DELETE", "/domains/1?revision=1", nil},
		{"POST", "/domains/1/check", nil},
		{"POST", "/domains/1/provider-check", nil},
		{"GET", "/rehearsal-draft", nil},
		{"GET", "/rehearsal-draft/migration-gate/1", nil},
		{"PUT", "/rehearsal-draft", rehearsalPayload{SourceID: host, DestinationID: f.dst.ID, DestinationIPv4: f.dst.IP}},
		{"POST", "/rehearsal-draft/preflight", map[string]any{"revision": 1}},
		{"POST", "/rehearsal-draft/recovery-reference", map[string]any{"revision": 1}},
		{"GET", "/export-inventory", nil},
		{"GET", "/host-checks", nil},
		{"GET", "/activity", nil},
		{"GET", "/overview", nil},
		{"PUT", "/settings", map[string]string{"project": "pangolin", "backupDirectory": "/data/backups"}},
		{"GET", "/staged-archive", nil},
		{"GET", "/staged-archive/preflight", nil},
		{"POST", "/staged-archive", map[string]any{}},
		{"POST", "/staged-archive/allocate", map[string]any{}},
		{"POST", "/retention-plan", map[string]any{}},
		{"POST", "/staged-archives/migration-backup/acknowledge", map[string]any{}},
		{"PUT", "/staged-archives/migration-backup/protection", map[string]any{"protected": true}},
		{"POST", "/staged-archives/migration-backup/check-copy", map[string]any{}},
		{"POST", "/staged-archives/migration-backup/export", map[string]any{}},
		{"POST", "/staged-archives/migration-backup/quarantine", map[string]any{}},
		{"POST", "/staged-archives/migration-backup/quarantine-review", map[string]any{}},
		{"POST", "/staged-archives/migration-backup/quarantine-delete", map[string]any{}},
		{"POST", "/staged-archives/migration-backup/return-from-quarantine", map[string]any{}},
		{"POST", "/staged-archives/migration-backup/retire-missing", map[string]any{}},
		{"GET", "/staged-archives/migration-backup/rescue-stage", nil},
		{"POST", "/staged-archives/migration-backup/rescue-stage", map[string]any{}},
		{"DELETE", "/staged-archives/migration-backup/rescue-stage", nil},
		{"POST", "/staged-archives/migration-backup/recovery-challenge", map[string]any{}},
		{"DELETE", "/staged-archives/migration-backup/recovery-challenge", nil},
		{"POST", "/staged-archives/migration-backup/recovery-receipt", map[string]any{}},
		{"POST", "/managed-migration/1/preflight", map[string]any{}},
		{"POST", "/managed-migration/1", map[string]any{}},
		{"GET", "/managed-migration/1", nil},
		{"GET", "/backup-schedule", nil},
		{"PUT", "/backup-schedule/pause", map[string]any{"paused": true}},
		{"PUT", "/backup-schedule/cadence", map[string]any{"every": "daily"}},
		{"POST", "/updates/apply", map[string]any{}},
	}
	for _, route := range routes {
		rec := inventoryRequest(t, f.h, route.method, route.path, route.body, inventoryOrigin, true)
		body := rec.Body.String()
		if rec.Code == 0 || strings.Contains(body, "sql:") || strings.Contains(body, "database is closed") {
			t.Errorf("%s %s leaked the store failure: %d %s", route.method, route.path, rec.Code, body)
		}
		if rec.Code >= 200 && rec.Code < 300 && route.method != http.MethodGet {
			t.Errorf("%s %s claimed success without a store: %d %s", route.method, route.path, rec.Code, body)
		}
		t.Logf("%s %s -> %d", route.method, route.path, rec.Code)
	}
}
