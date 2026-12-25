//go:build linux

package controller

import (
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func TestParseMoveModes(t *testing.T) {
	for raw, want := range map[string]string{
		"":                          "automatic,assisted,manual",
		" manual ":                  "manual",
		"Manual, automatic":         "automatic,manual",
		"assisted,manual,automatic": "automatic,assisted,manual",
	} {
		got, err := parseMoveModes(raw)
		if err != nil || strings.Join(got, ",") != want {
			t.Errorf("%q: %v %v", raw, got, err)
		}
	}
	for _, raw := range []string{"manual,manual", "cloud", "automatic,", ","} {
		if _, err := parseMoveModes(raw); err == nil {
			t.Errorf("%q accepted", raw)
		}
	}
	if _, err := makeInventory(nil, nil, InventoryOptions{MoveModes: "sideways"}); err == nil {
		t.Error("controller started with an unknown move mode")
	}
	var e inventoryEndpoints
	if !e.offersMoveMode("") || !e.offersMoveMode(state.MoveManual) || len(e.offeredMoveModes()) != 3 {
		t.Error("an unconfigured controller should offer every mode")
	}
	if _, ok := savedMoveMode("sideways"); ok {
		t.Error("unknown mode name accepted")
	}
}

func saveMode(t *testing.T, f migrationFlow, revision int64, mode string) (int, string) {
	t.Helper()
	draft, err := f.e.db.Rehearsal(t.Context())
	if err != nil || draft == nil {
		t.Fatal(err)
	}
	body := rehearsalPayload{ExpectedRevision: &revision, SourceID: draft.Selection.SourceID, DestinationID: draft.Selection.DestinationID,
		DomainIDs: draft.Selection.DomainIDs, DestinationIPv4: draft.Selection.DestinationIPv4, MoveMode: mode}
	w := inventoryRequest(t, f.h, "PUT", "/rehearsal-draft", body, inventoryOrigin, true)
	return w.Code, w.Body.String()
}

// A manual move is saved and reviewed like any other, but the controller
// runs nothing for it and says so.
func TestManualMoveRunsNothing(t *testing.T) {
	f := newMigrationFlow(t)
	if code, body := saveMode(t, f, 1, "manual"); code != 200 || !strings.Contains(body, `"moveMode":"manual"`) || !strings.Contains(body, `"moveModes":["automatic","assisted","manual"]`) {
		t.Fatalf("save returned %d %s", code, body)
	}
	gate := assertDecoded[migrationGate](t, inventoryRequest(t, f.h, "GET", "/rehearsal-draft/migration-gate/2", nil, inventoryOrigin, true), 200)
	if gate.MoveMode != "manual" || gate.ManagedDashboard != "" || !strings.Contains(strings.Join(gate.Blockers, ","), "manual_move_selected") {
		t.Fatalf("gate %+v", gate)
	}
	w := f.postAt(t, 2, "/preflight", map[string]any{"planSha256": gate.PlanSHA256, "dashboard": f.dashboard})
	if w.Code != 409 || !strings.Contains(w.Body.String(), "set to manual") {
		t.Fatalf("preflight returned %d %s", w.Code, w.Body.String())
	}
	draft, _ := f.e.db.Rehearsal(t.Context())
	if _, ok := f.e.movePlan(t.Context(), draft, f.e.jobs.review, f.dashboard); ok {
		t.Fatal("built a plan for a manual move")
	}
}

// The owner of the controller can narrow the modes. A draft saved in a mode
// that is no longer offered is blocked until it is saved again.
func TestMoveModesNarrowedByOwner(t *testing.T) {
	f := newMigrationFlow(t)
	f.e.moveModes = []string{"manual"}
	if code, body := saveMode(t, f, 1, "automatic"); code != 422 || !strings.Contains(body, "Choose one of: manual") {
		t.Fatalf("save returned %d %s", code, body)
	}
	if code, _ := saveMode(t, f, 1, "sideways"); code != 422 {
		t.Fatalf("unknown mode saved with %d", code)
	}
	gate := assertDecoded[migrationGate](t, inventoryRequest(t, f.h, "GET", "/rehearsal-draft/migration-gate/1", nil, inventoryOrigin, true), 200)
	if gate.MoveMode != "automatic" || gate.ManagedDashboard != "" || !strings.Contains(strings.Join(gate.Blockers, ","), "move_mode_not_offered") {
		t.Fatalf("gate %+v", gate)
	}
	read := inventoryRequest(t, f.h, "GET", "/rehearsal-draft", nil, inventoryOrigin, true).Body.String()
	if !strings.Contains(read, `"moveModes":["manual"]`) {
		t.Fatalf("draft read %s", read)
	}
}

// The saved store refuses a mode it does not know.
func TestStoreRefusesUnknownMoveMode(t *testing.T) {
	f := newMigrationFlow(t)
	draft, _ := f.e.db.Rehearsal(t.Context())
	sel := draft.Selection
	sel.MoveMode = "sideways"
	if _, err := f.e.db.SaveRehearsal(t.Context(), 1, sel); err == nil {
		t.Fatal("stored an unknown move mode")
	}
}
