package notices

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func TestWebhookHMACSigningAndPresets(t *testing.T) {
	var mu sync.Mutex
	var headers []http.Header
	var bodies [][]byte

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		headers = append(headers, r.Header.Clone())
		bodies = append(bodies, body)
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	addr := strings.TrimPrefix(server.URL, "https://")
	secret := []byte("super-secret-hmac-key-material-32b")
	fixedNow := time.Unix(1766000000, 0).UTC()
	entry := state.Entry{ID: 7, At: "2026-12-18T12:00:00Z", Action: "backup_sealed", Subject: "scope:manual"}

	for _, preset := range []string{"standard", "slack", "discord", "ntfy", "healthchecks"} {
		w := Webhook{
			endpoint: "https://example.com/hook",
			secret:   secret,
			preset:   preset,
			client:   pinnedClient("example.com", addr, &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}),
		}
		if err := w.sendAt(t.Context(), entry, fixedNow); err != nil {
			t.Fatalf("preset %s sendAt failed: %v", preset, err)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 5 {
		t.Fatalf("expected 5 webhook deliveries, got %d", len(bodies))
	}
	for i, hdr := range headers {
		if strings.Contains(string(bodies[i]), "scope:manual") || strings.Contains(string(bodies[i]), "\"subject\"") {
			t.Fatalf("delivery %d disclosed a local audit subject", i)
		}
		ts := hdr.Get("X-PABU-Timestamp")
		sig := hdr.Get("X-PABU-Signature")
		if ts != "1766000000" {
			t.Fatalf("delivery %d unexpected timestamp %q", i, ts)
		}
		mac := hmac.New(sha256.New, secret)
		mac.Write([]byte(ts))
		mac.Write([]byte{'.'})
		mac.Write(bodies[i])
		want := "v1=" + hex.EncodeToString(mac.Sum(nil))
		if sig != want {
			t.Fatalf("delivery %d HMAC mismatch: got %q want %q", i, sig, want)
		}
	}

	// Verify Slack/Discord/ntfy/healthchecks envelope keys.
	var slack map[string]any
	if err := json.Unmarshal(bodies[1], &slack); err != nil || !strings.Contains(slack["text"].(string), "backup_sealed") {
		t.Fatalf("unexpected slack payload: %s", bodies[1])
	}
	var discord map[string]any
	if err := json.Unmarshal(bodies[2], &discord); err != nil || !strings.Contains(discord["content"].(string), "backup_sealed") {
		t.Fatalf("unexpected discord payload: %s", bodies[2])
	}
	var ntfy map[string]any
	if err := json.Unmarshal(bodies[3], &ntfy); err != nil || ntfy["title"] != "Pangolin Backup" {
		t.Fatalf("unexpected ntfy payload: %s", bodies[3])
	}
	var hc map[string]any
	if err := json.Unmarshal(bodies[4], &hc); err != nil || hc["status"] != "backup_sealed" {
		t.Fatalf("unexpected healthchecks payload: %s", bodies[4])
	}
}

func TestWebhookOutboxRetryAndConfirm(t *testing.T) {
	ctx := t.Context()
	temp := t.TempDir()
	if err := os.Chmod(temp, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := state.Open(filepath.Join(temp, "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	var failFirst atomicBool
	failFirst.Set(true)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if failFirst.Swap(false) {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	w := &Webhook{
		endpoint: "https://example.com/hook",
		receiver: "outbox-receiver",
		store:    db,
		client:   pinnedClient("example.com", strings.TrimPrefix(server.URL, "https://"), &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}),
	}
	if err := db.EnrollWebhook(ctx, w.receiver); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := db.ReserveStageArchive(ctx, "outbox-backup-1", now); err != nil {
		t.Fatal(err)
	}
	if err := db.FinishStageArchive(ctx, "outbox-backup-1", strings.Repeat("a", 64), now); err != nil {
		t.Fatal(err)
	}
	if err := w.take(ctx); err != nil {
		t.Fatalf("first take failed: %v", err)
	}
	st, err := w.Status(ctx)
	if err != nil || st.Pending == 0 {
		t.Fatalf("expected queued retry pending after 502, got %+v %v", st, err)
	}

	attempts, err := w.RecentAttempts(ctx)
	if err != nil || len(attempts) != 1 || attempts[0].Status != "pending" || attempts[0].Attempts != 1 ||
		attempts[0].NextAttemptAt == "" || attempts[0].Action != "backup_sealed" {
		t.Fatalf("retry was not exposed correctly: %+v (%v)", attempts, err)
	}
	eventID := attempts[0].EventID
	if err := db.RetryWebhookOutbox(ctx, w.receiver, eventID, time.Now().Add(-time.Second).Unix(), 5); err != nil {
		t.Fatal(err)
	}
	if err := w.take(ctx); err != nil {
		t.Fatal(err)
	}
	attempts, err = w.RecentAttempts(ctx)
	if err != nil || len(attempts) != 1 || attempts[0].EventID != eventID || attempts[0].Status != "delivered" ||
		attempts[0].Attempts != 2 || attempts[0].NextAttemptAt != "" {
		t.Fatalf("confirmed retry was not exposed correctly: %+v (%v)", attempts, err)
	}

	// SendTest returns delivered immediately once receiver recovers.
	res := w.SendTest(ctx)
	if res.Outcome != "delivered" || res.Event != "webhook_test" {
		t.Fatalf("unexpected SendTest outcome: %+v", res)
	}
	if err := db.EnrollWebhook(ctx, "replacement-receiver"); err != nil {
		t.Fatal(err)
	}
	if got, err := w.RecentAttempts(ctx); err != nil || len(got) != 0 {
		t.Fatalf("previous enrollment saw delivery history: %+v (%v)", got, err)
	}
}

type atomicBool struct {
	mu sync.Mutex
	v  bool
}

func (a *atomicBool) Set(b bool) {
	a.mu.Lock()
	a.v = b
	a.mu.Unlock()
}

func (a *atomicBool) Swap(b bool) bool {
	a.mu.Lock()
	old := a.v
	a.v = b
	a.mu.Unlock()
	return old
}
