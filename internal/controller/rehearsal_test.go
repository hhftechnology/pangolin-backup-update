package controller

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/hostssh"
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

func TestRehearsalPreflightChecksEnrolledPeersAndRejectsRevisionChanges(t *testing.T) {
	const destPin = "SHA256:BAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	dir := t.TempDir()
	for _, ref := range []string{"lab_key", "fixture_dest"} {
		if err := os.WriteFile(filepath.Join(dir, ref), []byte("fixture-key-material"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	h, e := inventoryFixture(t, InventoryOptions{SSHSecretDirectory: dir, EnrollmentsJSON: strings.TrimSuffix(fixtureEnrollment, "}") +
		`,"fixture_dest":{"address":"100.64.7.91:22","sshUser":"pabu","hostKeyFingerprint":"` + destPin + `"}}`})
	post := func(path string, body any) *rehearsalPreflight {
		r := inventoryRequest(t, h, http.MethodPost, path, body, inventoryOrigin, true)
		if strings.Contains(r.Body.String(), "fixture-key-material") || strings.Contains(r.Body.String(), "fixture_dest") {
			t.Fatal("preflight exposed private enrollment material")
		}
		obs := assertDecoded[rehearsalPreflight](t, r, http.StatusOK)
		return &obs
	}
	src := fixtureHost()
	src.IP, src.CredentialRef = "100.64.7.90", "lab_key"
	dst := fixtureHost()
	dst.Name, dst.IP, dst.Role, dst.CredentialRef, dst.HostKeyFingerprint = "Destination", "100.64.7.91", "destination", "fixture_dest", destPin
	source := assertDecoded[state.Host](t, inventoryRequest(t, h, http.MethodPost, "/hosts", src, inventoryOrigin, true), 201)
	dest := assertDecoded[state.Host](t, inventoryRequest(t, h, http.MethodPost, "/hosts", dst, inventoryOrigin, true), 201)
	record := assertDecoded[state.Domain](t, inventoryRequest(t, h, http.MethodPost, "/domains", fixtureDomain(source.ID), inventoryOrigin, true), 201)
	selection := state.RehearsalSelection{SourceID: source.ID, DestinationID: dest.ID, DomainIDs: []int64{record.ID}, DestinationIPv4: "8.8.4.4"}
	if _, err := e.db.SaveRehearsal(t.Context(), 0, selection); err != nil {
		t.Fatal(err)
	}

	const path = "/rehearsal-draft/preflight"
	body := map[string]int{"revision": 1}
	var calls []string
	e.preflight = func(_ context.Context, cfg hostssh.Config) (hostssh.Report, error) {
		calls = append(calls, cfg.Address)
		busy := cfg.HostKeyFingerprint == destPin
		return hostssh.Report{Version: 1, Project: "pangolin", FreeBytes: 2000, Ports: []hostssh.Listener{{Protocol: "tcp", Port: 443, Busy: busy}}}, nil
	}
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, path, body, inventoryOrigin, false), 401)
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, path, body, "https://other.example.test", true), 403)
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, path, map[string]int{"revision": 1, "hostId": 7}, inventoryOrigin, true), 400)
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, path, map[string]int{"revision": 2}, inventoryOrigin, true), 409)
	if len(calls) != 0 {
		t.Fatal("rejected requests reached SSH")
	}
	if got := post(path, body); got.Revision != 1 || got.Source.Ports[0].Busy || !got.Destination.Ports[0].Busy ||
		!slices.Equal(calls, []string{"100.64.7.90:22", "100.64.7.91:22"}) {
		t.Fatalf("unexpected paired readings: %+v", got)
	}
	e.preflight = func(_ context.Context, cfg hostssh.Config) (hostssh.Report, error) {
		if cfg.Address == "100.64.7.91:22" {
			return hostssh.Report{}, errors.New("fixture-key-material")
		}
		return hostssh.Report{Version: 1, Project: "pangolin"}, nil
	}
	partial := inventoryRequest(t, h, http.MethodPost, path, body, inventoryOrigin, true)
	assertStatus(t, partial, 502)
	if strings.Contains(partial.Body.String(), "fixture-key-material") || strings.Contains(partial.Body.String(), "source") {
		t.Fatal("error exposed a partial report or raw diagnostics")
	}
	e.preflight = func(ctx context.Context, cfg hostssh.Config) (hostssh.Report, error) {
		if cfg.Address == "100.64.7.91:22" {
			if _, err := e.db.SaveRehearsal(ctx, 1, selection); err != nil {
				t.Fatal(err)
			}
		}
		return hostssh.Report{Version: 1, Project: "pangolin"}, nil
	}
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, path, body, inventoryOrigin, true), 409)
}
