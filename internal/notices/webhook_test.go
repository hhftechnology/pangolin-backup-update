package notices

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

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
