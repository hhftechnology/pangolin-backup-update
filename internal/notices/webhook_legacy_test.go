package notices

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

// legacyStore hides the outbox and attempt history, like an older store.
type legacyStore struct{ Store }

func TestWebhookLegacyNoticesAreTriedOnce(t *testing.T) {
	ctx := t.Context()
	temp := t.TempDir()
	if err := os.Chmod(temp, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := state.Open(filepath.Join(temp, "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	w := &Webhook{
		endpoint: "https://example.com/notice", receiver: "legacy-receiver", store: legacyStore{db},
		client: pinnedClient("example.com", strings.TrimPrefix(server.URL, "https://"), &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}),
	}
	if err := db.EnrollWebhook(ctx, w.receiver); err != nil {
		t.Fatal(err)
	}
	if err := w.take(ctx); err != nil || calls.Load() != 0 {
		t.Fatalf("legacy store with no notice sent %d: %v", calls.Load(), err)
	}
	for _, id := range []string{"first-backup", "second-backup"} {
		now := time.Now()
		if err := db.ReserveStageArchive(ctx, id, now); err != nil {
			t.Fatal(err)
		}
		if err := db.FinishStageArchive(ctx, id, strings.Repeat("a", 64), now); err != nil {
			t.Fatal(err)
		}
		if err := w.take(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("legacy notices tried %d times", calls.Load())
	}
	if attempts, err := w.RecentAttempts(ctx); attempts != nil || err != nil {
		t.Fatalf("legacy store reported attempts: %v %v", attempts, err)
	}
	var none *Webhook
	if attempts, err := none.RecentAttempts(ctx); attempts != nil || err != nil {
		t.Fatal("disabled webhook reported attempts")
	}
}

func TestWebhookTestAndClientEdges(t *testing.T) {
	w := &Webhook{endpoint: "https://[::1", receiver: "r", client: http.DefaultClient}
	if got := w.SendTest(t.Context()); got.Outcome != "unconfirmed" {
		t.Fatalf("unsendable test reported %+v", got)
	}
	client := pinnedClient("example.com", "[::1]:1", nil)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.com/", nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp, err := client.Do(req); err == nil {
		_ = resp.Body.Close()
		t.Fatal("closed IPv6 port answered")
	}
	resolver := dnsValidatedClient("receiver.invalid", &tls.Config{MinVersion: tls.VersionTLS12})
	req, err = http.NewRequestWithContext(ctx, http.MethodGet, "https://receiver.invalid/", nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp, err := resolver.Do(req); err == nil {
		_ = resp.Body.Close()
		t.Fatal("unresolvable receiver answered")
	}
}

// racingOutboxStore records a notice just after an empty outbox batch, the
// moment a controller goroutine can record one between the two queries.
type racingOutboxStore struct {
	*state.Store
	record func()
}

func (s *racingOutboxStore) TakeWebhookBatch(ctx context.Context, receiver string, now int64, limit int) ([]state.WebhookOutboxItem, error) {
	batch, err := s.Store.TakeWebhookBatch(ctx, receiver, now, limit)
	if err == nil && len(batch) == 0 && s.record != nil {
		s.record()
		s.record = nil
	}
	return batch, err
}

func TestWebhookOutboxEmptyBatchSkipsLegacyPath(t *testing.T) {
	ctx := t.Context()
	temp := t.TempDir()
	if err := os.Chmod(temp, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := state.Open(filepath.Join(temp, "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	store := &racingOutboxStore{Store: db, record: func() {
		now := time.Now()
		if err := db.ReserveStageArchive(ctx, "raced-backup", now); err != nil {
			t.Error(err)
		}
		if err := db.FinishStageArchive(ctx, "raced-backup", strings.Repeat("a", 64), now); err != nil {
			t.Error(err)
		}
	}}
	w := &Webhook{
		endpoint: "https://example.com/notice", receiver: "outbox-receiver", store: store,
		client: pinnedClient("example.com", strings.TrimPrefix(server.URL, "https://"), &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}),
	}
	if err := db.EnrollWebhook(ctx, w.receiver); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if err := w.take(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("raced notice delivered %d times, want once", calls.Load())
	}
	got, err := w.Status(ctx)
	if err != nil || got.Outcome != "delivered" || got.Pending != 0 {
		t.Fatalf("raced notice left %+v %v", got, err)
	}
}
