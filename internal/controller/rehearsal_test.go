package controller

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func TestRehearsalDraftBoundaryAndDrift(t *testing.T) {
	const destPin = "SHA256:BAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	h, _ := inventoryFixture(t, InventoryOptions{EnrollmentsJSON: `{"fixture_dest":{"address":"100.64.7.90:22","sshUser":"pabu","hostKeyFingerprint":"` + destPin + `"}}`})
	request := func(method, path string, body any) *rehearsalResponse {
		r := inventoryRequest(t, h, method, path, body, inventoryOrigin, true)
		x := assertDecoded[rehearsalResponse](t, r, http.StatusOK)
		return &x
	}
	const path = "/rehearsal-draft"
	assertStatus(t, inventoryRequest(t, h, http.MethodGet, path, nil, "", false), http.StatusUnauthorized)
	assertStatus(t, inventoryRequest(t, h, http.MethodPut, path, map[string]int{}, "https://untrusted.example.test", true), http.StatusForbidden)
	if x := request(http.MethodGet, path, nil); x.Draft != nil {
		t.Fatal("unexpected draft")
	}
	src := assertDecoded[state.Host](t, inventoryRequest(t, h, http.MethodPost, "/hosts", fixtureHost(), inventoryOrigin, true), http.StatusCreated)
	dest := fixtureHost()
	dest.Role, dest.Name, dest.IP = "destination", "New gateway", "100.64.7.90"
	dest.HostKeyFingerprint = destPin
	dest.CredentialRef = "fixture_dest"
	dst := assertDecoded[state.Host](t, inventoryRequest(t, h, http.MethodPost, "/hosts", dest, inventoryOrigin, true), http.StatusCreated)
	domain := fixtureDomain(src.ID)
	a := assertDecoded[state.Domain](t, inventoryRequest(t, h, http.MethodPost, "/domains", domain, inventoryOrigin, true), http.StatusCreated)
	domain.RecordType, domain.ExpectedIP = "AAAA", "2606:4700:4700::1111"
	aaaa := assertDecoded[state.Domain](t, inventoryRequest(t, h, http.MethodPost, "/domains", domain, inventoryOrigin, true), http.StatusCreated)
	rev := int64(0)
	payload := rehearsalPayload{ExpectedRevision: &rev, SourceID: src.ID, DestinationID: dst.ID, DomainIDs: []int64{a.ID}, DestinationIPv4: "8.8.4.4"}
	draft := request(http.MethodPut, path, payload).Draft
	if draft.Revision != 1 || draft.Stale || len(draft.Records) != 1 || draft.Records[0].DestinationIP != "8.8.4.4" || draft.Records[0].Name != a.Name ||
		!slices.Contains(draft.Blockers, "sibling_address_record_not_selected") || !slices.Contains(draft.Blockers, "cutover_not_available") {
		t.Fatalf("unexpected plan: %+v", draft)
	}
	r := inventoryRequest(t, h, http.MethodGet, path, nil, "", true)
	if strings.Contains(r.Body.String(), fixturePin) || strings.Contains(r.Body.String(), "credentialRef") {
		t.Fatal("SSH enrollment details leaked in draft")
	}
	assertStatus(t, inventoryRequest(t, h, http.MethodPut, path, payload, inventoryOrigin, true), http.StatusConflict)
	rev = 1
	payload.DomainIDs = []int64{aaaa.ID, a.ID}
	assertStatus(t, inventoryRequest(t, h, http.MethodPut, path, payload, inventoryOrigin, true), http.StatusUnprocessableEntity)
	payload.DomainIDs = []int64{a.ID}
	payload.DestinationIPv4 = dest.IP
	assertStatus(t, inventoryRequest(t, h, http.MethodPut, path, payload, inventoryOrigin, true), http.StatusBadRequest)
	if d := request(http.MethodGet, path, nil).Draft; d.Stale || d.Revision != 1 || len(d.Records) != 1 {
		t.Fatalf("rejected edit changed the draft: %+v", d)
	}
	assertStatus(t, inventoryRequest(t, h, http.MethodDelete, "/domains/1", nil, inventoryOrigin, true), http.StatusNoContent)
	if d := request(http.MethodGet, path, nil).Draft; !d.Stale || d.Revision != 1 || len(d.Records) != 1 {
		t.Fatalf("stale plan was not preserved: %+v", d)
	}
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, path, payload, inventoryOrigin, true), http.StatusMethodNotAllowed)
}
