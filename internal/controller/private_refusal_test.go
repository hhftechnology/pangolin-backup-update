package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

// TestPrivateStepRefusalSaysWhy covers issue 73: sign-in only checks the
// Origin header, so a signed-in operator behind an untrusted HTTPS proxy got
// "Check hosts from the private controller origin" with no hint of what to
// change. Every refusal now ends with the failed part of the rule.
func TestPrivateStepRefusalSaysWhy(t *testing.T) {
	db, err := state.Open(filepath.Join(t.TempDir(), "private", "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	handler := func(t *testing.T, origin string, proxies ...string) http.Handler {
		t.Helper()
		opts := InventoryOptions{}
		for _, p := range proxies {
			opts.TrustedProxies = append(opts.TrustedProxies, netip.MustParsePrefix(p))
		}
		h, err := WithSettings(fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("fixture")}},
			Overview{}, inventoryToken, origin, db, opts)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	const gateway = "172.18.0.1:40000"
	untrusted := handler(t, inventoryOrigin)
	trusted := handler(t, inventoryOrigin, "172.18.0.1/32")
	loopback := handler(t, "http://127.0.0.1:8088", "10.9.9.9/32")
	// Docker delivers the loopback port from the gateway, so an SSH tunnel
	// arrives from the trusted proxy's address with no forwarding header.
	loopbackGateway := handler(t, "http://127.0.0.1:8088", "172.18.0.1/32")
	// A 251-character hostname: refusals must still fit the dashboard's limit.
	longHost := strings.Repeat(strings.Repeat("a", 61)+".", 4) + "test"
	longOrigin := "https://" + longHost
	long := handler(t, longOrigin)
	longTrusted := handler(t, longOrigin, "172.18.0.1/32")
	for _, tc := range []struct {
		name    string
		h       http.Handler
		url     string
		origin  string
		remote  string
		headers map[string]string
		want    []string // empty: the origin rule lets the request through
	}{
		{"https proxy not trusted", untrusted, inventoryOrigin, inventoryOrigin, gateway, nil,
			[]string{"Check hosts from the private controller origin.", "sees this request as http://controller.example.test, not https://controller.example.test", "set PABU_TRUSTED_PROXIES to its address as the controller sees it, 172.18.0.1."}},
		{"https proxy trusted", trusted, inventoryOrigin, inventoryOrigin, gateway,
			map[string]string{"X-Forwarded-For": "192.168.1.20", "X-Forwarded-Proto": "https"}, nil},
		{"public browser behind trusted proxy", trusted, inventoryOrigin, inventoryOrigin, gateway,
			map[string]string{"X-Forwarded-For": "8.8.8.8", "X-Forwarded-Proto": "https"},
			[]string{"public address 8.8.8.8", "SSH tunnel"}},
		{"trusted proxy without forwarded client", trusted, inventoryOrigin, inventoryOrigin, gateway,
			map[string]string{"X-Forwarded-Proto": "https"},
			[]string{"trusted proxy at 172.18.0.1 must send exactly one X-Forwarded-For header"}},
		{"trusted proxy sends an over-long forwarded chain", trusted, inventoryOrigin, inventoryOrigin, gateway,
			map[string]string{"X-Forwarded-For": strings.Repeat("2001:db8:ffff:ffff:ffff:ffff:ffff:1, ", 15) + "192.168.1.20", "X-Forwarded-Proto": "https"},
			[]string{"X-Forwarded-For header over 512 bytes", "replace the header"}},
		{"wrong Origin header", trusted, inventoryOrigin, "https://other.example", gateway,
			map[string]string{"X-Forwarded-For": "192.168.1.20", "X-Forwarded-Proto": "https"},
			[]string{"Origin header is https://other.example, not https://controller.example.test"}},
		{"https proxy not trusted, long hostname", long, longOrigin, longOrigin, gateway, nil,
			[]string{"another address than PABU_PUBLIC_ORIGIN", "set PABU_TRUSTED_PROXIES to its address as the controller sees it, 172.18.0.1."}},
		{"wrong Origin header, long hostname", longTrusted, longOrigin, "https://other." + longHost, gateway,
			map[string]string{"X-Forwarded-For": "192.168.1.20", "X-Forwarded-Proto": "https"},
			[]string{"The Origin header is not PABU_PUBLIC_ORIGIN."}},
		{"loopback port with trusted proxies set", loopback, "http://127.0.0.1:8088", "http://127.0.0.1:8088", gateway, nil,
			[]string{"PABU_TRUSTED_PROXIES is set, so the loopback Compose port is not accepted"}},
		{"ssh tunnel through the gateway that is the trusted proxy", loopbackGateway, "http://127.0.0.1:8088", "http://127.0.0.1:8088", gateway, nil,
			[]string{"PABU_TRUSTED_PROXIES is set, so the loopback Compose port is not accepted"}},
		{"trusted proxy forwarding to a loopback Host still sends its header", loopbackGateway, "http://127.0.0.1:8088", "http://127.0.0.1:8088", gateway,
			map[string]string{"Forwarded": "for=192.168.1.20"},
			[]string{"trusted proxy at 172.18.0.1 must send exactly one X-Forwarded-For header"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("POST", tc.url+"/api/v1/hosts/missing/prerequisites", strings.NewReader(`{"revision":1}`))
			r.TLS = nil // the Compose controller listens on plain HTTP behind any proxy
			r.RemoteAddr = tc.remote
			r.SetBasicAuth("operator", inventoryToken)
			r.Header.Set("Origin", tc.origin)
			r.Header.Set("Content-Type", "application/json")
			for k, v := range tc.headers {
				r.Header.Set(k, v)
			}
			w := httptest.NewRecorder()
			tc.h.ServeHTTP(w, r)
			body := w.Body.String()
			if len(tc.want) == 0 {
				if w.Code == http.StatusForbidden {
					t.Fatalf("refused an allowed request: %s", body)
				}
				return
			}
			if w.Code != http.StatusForbidden {
				t.Fatalf("status %d, want 403: %s", w.Code, body)
			}
			var refusal struct{ Error string }
			if err := json.Unmarshal(w.Body.Bytes(), &refusal); err != nil || len(refusal.Error) > maxProblemMessage {
				t.Fatalf("refusal of %d characters is over the dashboard limit or unreadable: %v", len(refusal.Error), err)
			}
			for _, part := range tc.want {
				if !strings.Contains(body, part) {
					t.Errorf("body %s lacks %q", body, part)
				}
			}
		})
	}
}
