package notices

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func webhookStore(t *testing.T) *state.Store {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "private")
	db, err := state.Open(filepath.Join(dir, "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func secretFile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestConfigureWithOptions(t *testing.T) {
	ctx := context.Background()
	store := webhookStore(t)
	const endpoint = "https://hooks.example.com/notify"
	if _, err := ConfigureWithOptions(ctx, Options{Endpoint: endpoint}, nil); err == nil {
		t.Fatal("configured without a store")
	}
	if w, err := ConfigureWithOptions(ctx, Options{}, store); err != nil || w != nil {
		t.Fatalf("empty options should disable delivery: %v %v", w, err)
	}
	urlFile := secretFile(t, endpoint+"\n")
	w, err := ConfigureWithOptions(ctx, Options{EndpointFile: urlFile, Address: "1.1.1.1", SecretFile: secretFile(t, strings.Repeat("s", 32)), Preset: "slack"}, store)
	if err != nil || w == nil || w.endpoint != endpoint || string(w.secret) != strings.Repeat("s", 32) {
		t.Fatalf("file-based configuration: %+v %v", w, err)
	}
	if v6, err := ConfigureWithOptions(ctx, Options{Endpoint: endpoint, Address: "2606:4700:4700::1111"}, store); err != nil || v6 == nil {
		t.Fatalf("public IPv6 pin: %v", err)
	}
	dns, err := ConfigureWithOptions(ctx, Options{Endpoint: endpoint, AllowDNS: true}, store)
	if err != nil || dns == nil || dns.receiver == w.receiver {
		t.Fatalf("DNS receiver: %v", err)
	}
	for name, opts := range map[string]Options{
		"url twice":        {Endpoint: endpoint, EndpointFile: urlFile, Address: "1.1.1.1"},
		"url file missing": {EndpointFile: filepath.Join(t.TempDir(), "none"), Address: "1.1.1.1"},
		"egress proxy":     {Endpoint: endpoint, Address: "1.1.1.1", EgressProxy: "http://proxy:3128"},
		"bad endpoint":     {Endpoint: "http://hooks.example.com/x", Address: "1.1.1.1"},
		"bad preset":       {Endpoint: endpoint, Address: "1.1.1.1", Preset: "carrier-pigeon"},
		"secret twice":     {Endpoint: endpoint, Address: "1.1.1.1", Secret: strings.Repeat("s", 32), SecretFile: secretFile(t, strings.Repeat("s", 32))},
		"secret too short": {Endpoint: endpoint, Address: "1.1.1.1", SecretFile: secretFile(t, "short")},
		"secret unread":    {Endpoint: endpoint, Address: "1.1.1.1", SecretFile: "relative/secret"},
		"private address":  {Endpoint: endpoint, Address: "10.0.0.5"},
		"not an address":   {Endpoint: endpoint, Address: "hooks.example.com"},
		"dns not allowed":  {Endpoint: endpoint},
	} {
		if _, err := ConfigureWithOptions(ctx, opts, store); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if legacy, err := Configure(ctx, endpoint, "1.1.1.1", store); err != nil || legacy == nil {
		t.Fatalf("Configure: %v", err)
	}
}

func TestNotificationClientsRefuseOtherTargets(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for name, client := range map[string]*http.Client{
		"pinned": pinnedClient("hooks.example.com", "1.1.1.1:443", nil),
		"dns":    dnsValidatedClient("localhost", nil),
	} {
		dial := client.Transport.(*http.Transport).DialContext
		if _, err := dial(ctx, "tcp", "elsewhere.example.com:443"); err == nil || !strings.Contains(err.Error(), "unapproved") {
			t.Fatalf("%s client dialled another host: %v", name, err)
		}
		if _, err := dial(ctx, "udp", "hooks.example.com:443"); err == nil {
			t.Fatalf("%s client dialled UDP", name)
		}
		if err := client.CheckRedirect(nil, nil); !errors.Is(err, http.ErrUseLastResponse) {
			t.Fatalf("%s client follows redirects", name)
		}
	}
	// localhost only resolves to loopback, which is never a receiver.
	dial := dnsValidatedClient("localhost", nil).Transport.(*http.Transport).DialContext
	if _, err := dial(ctx, "tcp", "localhost:443"); err == nil || !strings.Contains(err.Error(), "non-public") {
		t.Fatalf("loopback receiver: %v", err)
	}
	tls := pinnedClient("hooks.example.com", "[2606:4700:4700::1111]:443", nil).Transport.(*http.Transport).TLSClientConfig
	if tls.ServerName != "hooks.example.com" {
		t.Fatalf("server name %q", tls.ServerName)
	}
}
