package controller

import (
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func TestInventoryDeletesCheckTheRevision(t *testing.T) {
	h, _ := inventoryFixture(t, InventoryOptions{})
	req := func(method, path string, body any) int {
		return inventoryRequest(t, h, method, path, body, inventoryOrigin, true).Code
	}
	host := assertDecoded[state.Host](t, inventoryRequest(t, h, "POST", "/hosts", fixtureHost(), inventoryOrigin, true), 201)
	domain := fixtureDomain(host.ID)
	domain.ExpectedIP = host.IP
	saved := assertDecoded[state.Domain](t, inventoryRequest(t, h, "POST", "/domains", domain, inventoryOrigin, true), 201)
	domainPath := "/domains/" + strconv.FormatInt(saved.ID, 10)
	hostPath := "/hosts/" + strconv.FormatInt(host.ID, 10)

	if code := req("DELETE", domainPath+"?revision=abc", nil); code != http.StatusBadRequest {
		t.Fatalf("malformed revision returned %d", code)
	}
	if code := req("DELETE", domainPath+"?revision=0", nil); code != http.StatusBadRequest {
		t.Fatalf("zero revision returned %d", code)
	}
	if code := req("DELETE", domainPath+"?revision="+strconv.FormatInt(saved.Revision+1, 10), nil); code != http.StatusConflict && code != http.StatusPreconditionFailed {
		t.Fatalf("stale revision returned %d", code)
	}
	if code := req("DELETE", domainPath+"?revision="+strconv.FormatInt(saved.Revision, 10), nil); code != http.StatusNoContent {
		t.Fatalf("current revision returned %d", code)
	}
	if code := req("DELETE", hostPath, `{"x":1}`); code != http.StatusBadRequest {
		t.Fatalf("delete with a body returned %d", code)
	}
	if code := inventoryRequest(t, h, "DELETE", hostPath, nil, "https://elsewhere.example.test", true).Code; code != http.StatusForbidden {
		t.Fatalf("cross-origin delete returned %d", code)
	}
	if code := req("DELETE", hostPath+"?revision="+strconv.FormatInt(host.Revision, 10), nil); code != http.StatusNoContent {
		t.Fatalf("host delete returned %d", code)
	}
	if code := req("DELETE", hostPath, nil); code != http.StatusNotFound {
		t.Fatalf("second delete returned %d", code)
	}
}

func TestInventoryRejectsInvalidRecords(t *testing.T) {
	h, _ := inventoryFixture(t, InventoryOptions{})
	host := assertDecoded[state.Host](t, inventoryRequest(t, h, "POST", "/hosts", fixtureHost(), inventoryOrigin, true), 201)
	post := func(path string, body any) int {
		return inventoryRequest(t, h, "POST", path, body, inventoryOrigin, true).Code
	}
	badHost := fixtureHost()
	badHost.ExpectedRevision = 3
	if code := post("/hosts", badHost); code != http.StatusBadRequest {
		t.Fatalf("new host with a revision returned %d", code)
	}
	for name, change := range map[string]func(*domainPayload){
		"porkbun zone":     func(d *domainPayload) { d.Provider, d.ZoneID = "porkbun", strings.Repeat("a", 32) },
		"unknown provider": func(d *domainPayload) { d.Provider = "route53" },
		"cloudflare zone":  func(d *domainPayload) { d.Provider, d.ZoneID = "cloudflare", "short" },
		"aaaa with ipv4":   func(d *domainPayload) { d.RecordType = "AAAA" },
		"new with rev":     func(d *domainPayload) { d.ExpectedRevision = 2 },
	} {
		d := fixtureDomain(host.ID)
		d.ExpectedIP = host.IP
		change(&d)
		if code := post("/domains", d); code != http.StatusBadRequest {
			t.Errorf("%s returned %d", name, code)
		}
	}
	upper := fixtureDomain(host.ID)
	upper.ExpectedIP, upper.Provider, upper.ZoneID = host.IP, "cloudflare", strings.Repeat("A", 32)
	saved := assertDecoded[state.Domain](t, inventoryRequest(t, h, "POST", "/domains", upper, inventoryOrigin, true), 201)
	if saved.ZoneID != strings.Repeat("a", 32) {
		t.Fatalf("zone id not normalized: %q", saved.ZoneID)
	}
}
