package controller

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func TestHandlerAuthAndOriginEdges(t *testing.T) {
	const origin = "https://pabu.example"
	h, err := WithSettings(files, Overview{Project: "pangolin", BackupDirectory: "/data/backups"}, secret, origin, testHTTPState(t), InventoryOptions{
		TrustedProxies: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")},
		NotificationStatus: func(context.Context) (state.WebhookStatus, error) {
			return state.WebhookStatus{Outcome: "delivered"}, nil
		},
		NotificationHistory: func(context.Context) ([]state.WebhookAttempt, error) { return nil, errors.New("history unavailable") },
	})
	if err != nil {
		t.Fatal(err)
	}
	send := func(method, target string, change func(*http.Request)) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, target, nil)
		r.RemoteAddr = "10.1.2.3:4444"
		r.SetBasicAuth("operator", secret)
		if change != nil {
			change(r)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if rec := send(http.MethodGet, origin+"/api/v1/notification-status", nil); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("unreadable delivery history answered %d", rec.Code)
	}
	if rec := send(http.MethodGet, origin+"/assets/..%2fsecret", nil); rec.Code != http.StatusNotFound {
		t.Errorf("escaping asset path answered %d", rec.Code)
	}
	forwarded := func(r *http.Request) {
		r.Header.Set("X-Forwarded-Host", "attacker.example")
		r.Header.Set("X-Forwarded-Proto", "https")
		r.Header.Set("Origin", "https://attacker.example")
	}
	if rec := send(http.MethodPost, "https://attacker.example/api/v1/logout", forwarded); rec.Code != http.StatusForbidden {
		t.Errorf("request for another host answered %d", rec.Code)
	}
	limited := false
	for range 40 {
		rec := send(http.MethodGet, origin+"/api/v1/overview", func(r *http.Request) {
			r.RemoteAddr = "203.0.113.9:5555"
			r.SetBasicAuth("operator", "wrong")
		})
		if rec.Code == http.StatusTooManyRequests {
			limited = rec.Header().Get("Retry-After") != ""
			break
		}
	}
	if !limited {
		t.Error("repeated failed sign-ins were never slowed down")
	}
}
