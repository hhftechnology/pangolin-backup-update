package controller

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func TestHostCheckEndpointRefusals(t *testing.T) {
	server := newFakeSSH(t, probeAnswer("this is not a prerequisite report\n"))
	redirectDial(t, server)
	h, e := inventoryFixture(t, InventoryOptions{})
	e.settings.canonicalOrigin = inventoryOrigin
	input := fixtureHost()
	input.HostKeyFingerprint = server.fingerprint
	host := assertDecoded[state.Host](t, inventoryRequest(t, h, "POST", "/hosts", input, inventoryOrigin, true), 201)
	path := "/hosts/" + strconv.FormatInt(host.ID, 10) + "/prerequisites"
	body := map[string]any{"revision": host.Revision, "privateKey": server.clientPEM}
	check := func(path, origin string, status int) {
		t.Helper()
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("POST", inventoryOrigin+"/api/v1"+path, bytes.NewReader(data))
		r.RemoteAddr = "127.0.0.1:4321"
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/json")
		r.SetBasicAuth("operator", inventoryToken)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		assertStatus(t, w, status)
	}
	check(path, "https://elsewhere.example", 403)
	check("/hosts/not-a-number/prerequisites", inventoryOrigin, 404)
	e.sshSlot <- struct{}{}
	check(path, inventoryOrigin, 409)
	<-e.sshSlot
	// Signed in, but the host answered with something that is not a report.
	check(path, inventoryOrigin, 502)
}
