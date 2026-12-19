package controller

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/hostcheck"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func TestHostStackFolderIsSavedAndChecked(t *testing.T) {
	var asked []string
	server := newFakeSSH(t, func(cmd string, _ io.Reader, out io.Writer) uint32 {
		asked = append(asked, cmd)
		facts := strings.Replace(readyHostFacts, "stack=present\ncompose_file=ok\ndb=readable", "stack=absent\ncompose_file=missing\ndb=missing", 1)
		_, _ = io.WriteString(out, "found_stack=/srv/pangolin\n"+facts)
		return 0
	})
	redirectDial(t, server)
	h, e := inventoryFixture(t, InventoryOptions{})
	e.settings.canonicalOrigin = inventoryOrigin
	input := fixtureHost()
	input.HostKeyFingerprint = server.fingerprint
	input.StackPath = "/srv/../etc"
	assertStatus(t, inventoryRequest(t, h, "POST", "/hosts", input, inventoryOrigin, true), 400)
	input.StackPath = hostcheck.DefaultStack
	host := assertDecoded[state.Host](t, inventoryRequest(t, h, "POST", "/hosts", input, inventoryOrigin, true), 201)
	if host.StackPath != "" {
		t.Fatalf("default folder stored as %q", host.StackPath)
	}
	check := func(host state.Host) hostCheckView {
		t.Helper()
		data, err := json.Marshal(map[string]any{"revision": host.Revision, "privateKey": server.clientPEM})
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("POST", inventoryOrigin+"/api/v1/hosts/"+strconv.FormatInt(host.ID, 10)+"/prerequisites", bytes.NewReader(data))
		r.RemoteAddr = "127.0.0.1:4321"
		r.Header.Set("Origin", inventoryOrigin)
		r.Header.Set("Content-Type", "application/json")
		r.SetBasicAuth("operator", inventoryToken)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return assertDecoded[hostCheckView](t, w, 200)
	}
	view := check(host)
	if view.FoundStack != "/srv/pangolin" || asked[len(asked)-1] != hostcheck.Command() {
		t.Fatalf("default check: %+v", view)
	}
	input.StackPath = "/srv/pangolin"
	input.ExpectedRevision = host.Revision
	host = assertDecoded[state.Host](t, inventoryRequest(t, h, "PUT", "/hosts/"+strconv.FormatInt(host.ID, 10), input, inventoryOrigin, true), 200)
	if host.StackPath != "/srv/pangolin" {
		t.Fatalf("saved folder %q", host.StackPath)
	}
	view = check(host)
	if view.FoundStack != "" || asked[len(asked)-1] != hostcheck.CommandFor("/srv/pangolin") {
		t.Fatalf("saved folder check: %+v", view)
	}
}
