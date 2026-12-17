package controller

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func TestNotificationStatusIsAuthenticatedAndRedacted(t *testing.T) {
	const route = "/notification-status"
	off, _ := inventoryFixture(t, InventoryOptions{})
	out := assertDecoded[state.WebhookStatus](t, inventoryRequest(t, off, http.MethodGet, route, nil, "", true), http.StatusOK)
	if out.Outcome != "off" {
		t.Fatalf("unexpected disabled status: %+v", out)
	}
	h, _ := inventoryFixture(t, InventoryOptions{NotificationStatus: func(context.Context) (state.WebhookStatus, error) {
		return state.WebhookStatus{}, errors.New("receiver detail must stay private")
	}})
	assertStatus(t, inventoryRequest(t, h, http.MethodGet, route, nil, "", false), http.StatusUnauthorized)
	rejected := inventoryRequest(t, h, http.MethodGet, route, nil, "", true)
	assertStatus(t, rejected, http.StatusServiceUnavailable)
	if strings.Contains(rejected.Body.String(), "receiver detail") {
		t.Fatal("status exposed the internal error")
	}
}
