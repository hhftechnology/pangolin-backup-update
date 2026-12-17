package controller

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/dnsprovider"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func TestEnrolledProviderRead(t *testing.T) {
	const origin = "http://127.0.0.1:8088"
	const zone = "0123456789abcdef0123456789abcdef"
	const key = "throwaway-provider-fixture"
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "selfhost"), []byte(key), 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := state.Open(filepath.Join(dir, "db", "controller.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	settings := &settingsEndpoints{defaults: Overview{Project: "pangolin", BackupDirectory: "/data/backups"}, origin: origin, db: db}
	inv, err := makeInventory(settings, db, InventoryOptions{
		DNSReadEnrollmentsJSON: `[{"provider":"cloudflare","zone":"example.net","zoneId":"` + zone + `","tokenRef":"selfhost"}]`,
		DNSSecretDirectory:     dir,
	})
	if err != nil {
		t.Fatal(err)
	}
	settings.inventory = inv
	app, err := handler(files, settings.defaults, secret, settings)
	if err != nil {
		t.Fatal(err)
	}
	host, err := db.PutHost(t.Context(), state.Host{Name: "Fixture host", Role: "destination", IP: "1.1.1.1", SSHPort: 22, SSHUser: "pabu", HostKeyFingerprint: "SHA256:" + strings.Repeat("A", 43)})
	if err != nil {
		t.Fatal(err)
	}
	row, err := db.PutDomain(t.Context(), state.Domain{Name: "app.example.net", ZoneID: zone, Provider: "cloudflare", HostID: host.ID, RecordType: "AAAA", ExpectedIP: "2620:fe::fe"})
	if err != nil {
		t.Fatal(err)
	}
	matching := "/api/v1/domains/" + strconv.FormatInt(row.ID, 10) + "/provider-check"
	calls := 0
	inv.provider.check = func(_ context.Context, q dnsprovider.Query, c dnsprovider.Credentials) (dnsprovider.Observation, error) {
		calls++
		if q.Zone != "example.net" || q.ZoneID != zone || q.Name != row.Name || q.Type != row.RecordType || q.ExpectedIP.String() != row.ExpectedIP || c.CloudflareToken != key {
			t.Error("read did not use the exact enrolled zone and saved domain")
		}
		return dnsprovider.Observation{Status: "match", Proxied: true}, nil
	}
	request := func(path, providedOrigin string, authed bool, code int) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, origin+path, nil)
		if authed {
			req.SetBasicAuth("operator", secret)
		}
		if providedOrigin != "" {
			req.Header.Set("Origin", providedOrigin)
		}
		out := httptest.NewRecorder()
		app.ServeHTTP(out, req)
		if out.Code != code || strings.Contains(out.Body.String(), key) {
			t.Fatalf("response status %d; expected %d, or unsafe response", out.Code, code)
		}
		return out.Body.String()
	}
	request(matching, origin, false, 401)
	request(matching, "", true, 403)
	request(matching, "http://another.example", true, 403)
	other, err := db.PutDomain(t.Context(), state.Domain{Name: "outside.example.org", ZoneID: zone, Provider: "cloudflare", HostID: host.ID, RecordType: "A", ExpectedIP: "9.9.9.9"})
	if err != nil {
		t.Fatal(err)
	}
	request("/api/v1/domains/"+strconv.FormatInt(other.ID, 10)+"/provider-check", origin, true, 409)
	if calls != 0 {
		t.Fatal("unauthorized provider request was sent")
	}
	if body := request(matching, origin, true, 200); !strings.Contains(body, `"proxied":true`) || calls != 1 {
		t.Fatal("match did not report proxied result")
	}
	inv.provider.check = func(context.Context, dnsprovider.Query, dnsprovider.Credentials) (dnsprovider.Observation, error) {
		return dnsprovider.Observation{}, errors.New("do not echo " + key)
	}
	request(matching, origin, true, 502)
	inv.provider.check = func(ctx context.Context, _ dnsprovider.Query, _ dnsprovider.Credentials) (dnsprovider.Observation, error) {
		updated := row
		updated.ExpectedIP = "2606:4700:4700::1111"
		if _, err := db.PutDomain(ctx, updated); err != nil {
			t.Error(err)
		}
		return dnsprovider.Observation{Status: "match"}, nil
	}
	request(matching, origin, true, 409)
}
