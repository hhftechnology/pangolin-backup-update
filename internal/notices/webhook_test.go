package notices

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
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

func TestPinnedTLSAndRedirectRefusal(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		var got state.Entry
		if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&got) != nil || got.ID != 42 || got.Action != "backup_sealed" {
			t.Error("wrong projected envelope")
		}
		if requests.Load() == 2 {
			http.Redirect(w, r, "https://unapproved.example/", http.StatusTemporaryRedirect)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	host := "example.com"
	if err := server.Certificate().VerifyHostname(host); err != nil {
		t.Fatal(err)
	}
	addr := strings.TrimPrefix(server.URL, "https://")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	webhook := Webhook{endpoint: "https://" + host + "/notice", client: pinnedClient(host, addr, &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12})}
	notice := state.Entry{ID: 42, At: "2026-12-17T12:00:00Z", Action: "backup_sealed"}
	if err := webhook.send(t.Context(), notice); err != nil {
		t.Fatal(err)
	}
	if err := webhook.send(t.Context(), notice); err == nil || requests.Load() != 2 {
		t.Fatal("redirect accepted or extra request sent")
	}
	webhook.client = pinnedClient(host, addr, nil)
	if err := webhook.send(t.Context(), notice); err == nil || requests.Load() != 2 {
		t.Fatal("untrusted certificate accepted")
	}
	webhook.endpoint = "https://wrong.example/notice"
	webhook.client = pinnedClient("wrong.example", addr, &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12})
	if err := webhook.send(t.Context(), notice); err == nil || requests.Load() != 2 {
		t.Fatal("wrong certificate hostname accepted")
	}
}

func TestReceiverConfigFailsClosed(t *testing.T) {
	for _, raw := range []string{"http://public.example/a", "https://public.example:444/a", "https://public.example/a?b", "https://public.example/a#secret", "https://user@public.example/a", "https://public.example/a%2fsecret", "https://127.0.0.1/a", "https://public.example/a/../b", "https://public.example//b"} {
		if _, err := endpointHost(raw); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
	for _, ip := range []string{"127.0.0.1", "10.0.0.1", "169.254.169.254", "100.64.0.1", "192.0.2.99", "198.18.1.1", "224.0.0.1", "::ffff:8.8.8.8", "::1", "example.com"} {
		if _, ok := publicIPv4(ip); ok {
			t.Errorf("accepted %q", ip)
		}
	}
	if _, ok := publicIPv4("1.1.1.1"); !ok {
		t.Error("valid public literal rejected")
	}
}

func TestWebhookStatusUsesRealLocalTLSAcknowledgement(t *testing.T) {
	ctx := t.Context()
	temp := t.TempDir()
	if err := os.Chmod(temp, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := state.Open(filepath.Join(temp, "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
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
		endpoint: "https://example.com/notice", receiver: "test-receiver", store: db,
		client: pinnedClient("example.com", strings.TrimPrefix(server.URL, "https://"), &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}),
	}
	if err := db.EnrollWebhook(ctx, w.receiver); err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		got, err := w.Status(ctx)
		if err != nil || got.Outcome != want || (want != "none" && (got.Event != "backup_sealed" || got.EventAt == "")) {
			t.Fatalf("wanted %s, got %+v %v", want, got, err)
		}
	}
	check("none")
	for _, pair := range []struct{ id, outcome string }{{"first-backup", "unconfirmed"}, {"second-backup", "delivered"}} {
		now := time.Now()
		if err := db.ReserveStageArchive(ctx, pair.id, now); err != nil {
			t.Fatal(err)
		}
		if err := db.FinishStageArchive(ctx, pair.id, strings.Repeat("a", 64), now); err != nil {
			t.Fatal(err)
		}
		if err := w.take(ctx); err != nil {
			t.Fatal(err)
		}
		check(pair.outcome)
		if err := w.take(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("replayed notice after unconfirmed or successful attempt: %d attempts", calls.Load())
	}
}

func TestReadSecretFileBoundsAndMode(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		name, data string
		mode       os.FileMode
		want       string
	}{
		{name: "private", data: " token ", mode: 0600, want: "token"},
		{name: "private-read-only", data: "token\n", mode: 0400, want: "token"},
		{name: "too-large", data: "123456789", mode: 0600},
		{name: "empty", mode: 0600},
		{name: "readable-by-group", data: "token", mode: 0640},
		{name: "executable", data: "token", mode: 0700},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := filepath.Join(dir, tc.name)
			if err := os.WriteFile(file, []byte(tc.data), tc.mode); err != nil {
				t.Fatal(err)
			}
			got, err := ReadSecretFile(file, 8)
			if tc.want == "" {
				if err == nil || got != "" {
					t.Fatal("unsafe secret file accepted")
				}
			} else if err != nil || got != tc.want {
				t.Fatalf("private secret file was not read: %v", err)
			}
		})
	}
}

func TestNotificationProxyRejectedBeforeEnrollment(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := state.Open(filepath.Join(dir, "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()

	for _, tc := range []struct {
		name, address string
		allowDNS      bool
	}{
		{name: "pinned", address: "1.1.1.1"},
		{name: "validated-dns", allowDNS: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := Options{
				Endpoint: "https://public.example/hook", Address: tc.address, AllowDNS: tc.allowDNS,
				EgressProxy: "https://proxy.example:8443",
			}
			if w, err := ConfigureWithOptions(t.Context(), opts, db); w != nil || err == nil || !strings.Contains(err.Error(), "direct HTTPS") {
				t.Fatalf("proxy setup was not rejected during configuration: %v", err)
			}
			opts.EgressProxy = ""
			w, err := ConfigureWithOptions(t.Context(), opts, db)
			if err != nil {
				t.Fatal(err)
			}
			transport, ok := w.client.Transport.(*http.Transport)
			if !ok || transport.Proxy != nil {
				t.Fatal("direct notification configuration installed a proxy")
			}
		})
	}
}
