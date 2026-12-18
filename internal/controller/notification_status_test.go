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

func TestNotificationStatusExposesOnlyRedactedAttemptHistory(t *testing.T) {
	const route = "/notification-status"
	h, endpoints := inventoryFixture(t, InventoryOptions{NotificationStatus: func(context.Context) (state.WebhookStatus, error) {
		return state.WebhookStatus{Outcome: "delivered"}, nil
	}})
	endpoints.settings.notificationHistory = func(context.Context) ([]state.WebhookAttempt, error) {
		return []state.WebhookAttempt{{EventID: 12, Action: "backup_sealed", OccurredAt: "2026-12-18T12:00:00Z", Attempts: 2, Status: "delivered"}}, nil
	}
	assertStatus(t, inventoryRequest(t, h, http.MethodGet, route, nil, "", false), http.StatusUnauthorized)
	res := inventoryRequest(t, h, http.MethodGet, route, nil, "", true)
	out := assertDecoded[struct {
		Outcome string                 `json:"outcome"`
		Recent  []state.WebhookAttempt `json:"recentAttempts"`
	}](t, res, http.StatusOK)
	if out.Outcome != "delivered" || len(out.Recent) != 1 || out.Recent[0].EventID != 12 ||
		out.Recent[0].Attempts != 2 || strings.Contains(res.Body.String(), "\"receiver\"") ||
		strings.Contains(res.Body.String(), "\"subject\"") {
		t.Fatalf("unexpected notification status: %s", res.Body.String())
	}
}
