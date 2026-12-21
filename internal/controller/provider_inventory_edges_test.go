package controller

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func TestProviderCheckRefusals(t *testing.T) {
	const origin = "http://127.0.0.1:8088"
	const zone = "0123456789abcdef0123456789abcdef"
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "selfhost"), []byte("throwaway-provider-fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	db := testHTTPState(t)
	settings := &settingsEndpoints{defaults: Overview{Project: "pangolin", BackupDirectory: "/data/backups"}, origin: origin, db: db}
	inv, err := makeInventory(settings, db, InventoryOptions{
		DNSReadEnrollmentsJSON: `[{"provider":"cloudflare","zone":"example.net","zoneId":"` + zone + `","tokenRef":"selfhost"},
			{"provider":"porkbun","zone":"example.org","apiKeyRef":"selfhost","secretKeyRef":"other"}]`,
		DNSSecretDirectory: dir,
	})
	if err != nil {
		t.Fatal(err)
	}
	settings.inventory = inv
	app, err := handler(files, secret, settings)
	if err != nil {
		t.Fatal(err)
	}
	host, err := db.PutHost(t.Context(), state.Host{Name: "Fixture host", Role: "destination", IP: "1.1.1.1", SSHPort: 22, SSHUser: "pabu", HostKeyFingerprint: "SHA256:" + strings.Repeat("A", 43)})
	if err != nil {
		t.Fatal(err)
	}
	put := func(d state.Domain) string {
		t.Helper()
		d.HostID = host.ID
		saved, err := db.PutDomain(t.Context(), d)
		if err != nil {
			t.Fatal(err)
		}
		return "/api/v1/domains/" + strconv.FormatInt(saved.ID, 10) + "/provider-check"
	}
	check := func(path string) int {
		req := httptest.NewRequest(http.MethodPost, origin+path, nil)
		req.SetBasicAuth("operator", secret)
		req.Header.Set("Origin", origin)
		out := httptest.NewRecorder()
		app.ServeHTTP(out, req)
		return out.Code
	}
	wildcard := put(state.Domain{Name: "*.example.org", Provider: "porkbun", RecordType: "A", ExpectedIP: "9.9.9.9"})
	if code := check(wildcard); code != http.StatusBadRequest {
		t.Errorf("Porkbun wildcard answered %d", code)
	}
	missingSecret := put(state.Domain{Name: "app.example.org", Provider: "porkbun", RecordType: "A", ExpectedIP: "9.9.9.9"})
	if code := check(missingSecret); code != http.StatusServiceUnavailable {
		t.Errorf("unreadable credential answered %d", code)
	}
	cloudflare := put(state.Domain{Name: "app.example.net", ZoneID: zone, Provider: "cloudflare", RecordType: "A", ExpectedIP: "9.9.9.9"})
	inv.dnsSlot <- struct{}{}
	if code := check(cloudflare); code != http.StatusTooManyRequests {
		t.Errorf("busy DNS check answered %d", code)
	}
	<-inv.dnsSlot
}
