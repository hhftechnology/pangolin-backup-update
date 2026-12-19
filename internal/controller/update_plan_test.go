package controller

import (
	"net/http"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/serviceinventory"
	"github.com/hhftechnology/pangolin-backup-update/internal/updateplan"
)

func TestUpdatePreviewIsAuthenticatedBoundedAndCannotApply(t *testing.T) {
	h, _ := inventoryFixture(t, InventoryOptions{})
	const route = "/update-plan"
	id := "sha256:" + strings.Repeat("a", 64)
	payload := map[string]any{
		"inventory": serviceinventory.Report{Services: []serviceinventory.Service{
			{Container: "test-gateway", State: "running", ConfiguredImage: "docker.io/fosrl/pangolin:1.28.3", ImageID: id},
		}},
		"targets": map[string][]updateplan.Target{"targets": {
			{Container: "test-gateway", ExpectedImageID: id, TargetImage: "docker.io/fosrl/pangolin:1.28.4@sha256:" + strings.Repeat("b", 64)},
		}},
	}
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, route, payload, inventoryOrigin, false), http.StatusUnauthorized)
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, route, payload, "https://elsewhere.example.test", true), http.StatusForbidden)
	got := assertDecoded[updateplan.Preview](t, inventoryRequest(t, h, http.MethodPost, route, payload, inventoryOrigin, true), http.StatusOK)
	if !got.DryRun || got.CanApply || len(got.Changes) != 1 || got.Changes[0].Status != "review_required" {
		t.Fatalf("unsafe preview: %+v", got)
	}
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, route,
		map[string]string{"large": strings.Repeat("a", maxUpdatePlanRequest+1)}, inventoryOrigin, true), http.StatusRequestEntityTooLarge)
	payload["unexpected"] = true
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, route, payload, inventoryOrigin, true), http.StatusBadRequest)
}
