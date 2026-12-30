package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/hostcheck"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func TestMountedQuickstartKey(t *testing.T) {
	server := newFakeSSH(t, probeAnswer(readyHostFacts))
	redirectDial(t, server)
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "quickstart")
	if err := os.WriteFile(keyPath, []byte(server.clientPEM), 0600); err != nil {
		t.Fatal(err)
	}
	raw := fmt.Sprintf("{\"quickstart\":{\"address\":\"10.10.10.2:22\",\"sshUser\":\"pabu\",\"hostKeyFingerprint\":%q}}", server.fingerprint)
	h, e := inventoryFixture(t, InventoryOptions{EnrollmentsJSON: raw, SSHSecretDirectory: dir})
	e.settings.canonicalOrigin = inventoryOrigin
	p := fixtureHost()
	p.IP, p.CredentialRef, p.HostKeyFingerprint = "10.10.10.2", "quickstart", server.fingerprint
	host := assertDecoded[state.Host](t, inventoryRequest(t, h, "POST", "/hosts", p, inventoryOrigin, true), 201)
	key, err := mountedHostKey(host, e.enrollments, dir)
	if err != nil || string(key) != server.clientPEM {
		t.Fatal("mounted key not loaded")
	}
	clear(key)
	changed := host
	changed.IP = "10.10.10.3"
	if _, err := mountedHostKey(changed, e.enrollments, dir); err == nil {
		t.Fatal("accepted unrelated private host")
	}
	path := fmt.Sprintf("/hosts/%d/prerequisites", host.ID)
	body := map[string]any{"revision": host.Revision, "privateKey": ""}
	if got := inventoryRequest(t, h, "POST", path, body, inventoryOrigin, true).Code; got != 403 {
		t.Fatalf("public prerequisite request returned %d", got)
	}
	payload, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest("POST", inventoryOrigin+"/api/v1"+path, bytes.NewReader(payload))
	request.RemoteAddr = "127.0.0.1:4321"
	request.Header.Set("Origin", inventoryOrigin)
	request.Header.Set("Content-Type", "application/json")
	request.SetBasicAuth("operator", inventoryToken)
	recorder := httptest.NewRecorder()
	h.ServeHTTP(recorder, request)
	assertStatus(t, recorder, 200)
	f := newManagedFixture(t, func(o *ManagedOptions) {
		o.Inventory.EnrollmentsJSON = raw
		o.Inventory.SSHSecretDirectory = dir
		o.backupTransport = func(_ context.Context, _ *remoteSource, cmd string, w io.Writer) error {
			switch {
			case cmd == hostcheck.Command():
				_, err := io.WriteString(w, readyHostFacts)
				return err
			case cmd == probeSQLite:
				_, err := io.WriteString(w, "ready\n")
				return err
			default:
				return fmt.Errorf("unexpected command")
			}
		}
	})
	host.ID, host.Revision = 0, 0
	host, err = f.db.PutHost(t.Context(), host)
	if err != nil {
		t.Fatal(err)
	}
	change := workerChange{HostID: host.ID, HostRevision: host.Revision, Recipient: generateRecoveryRecipient(t, f)}
	b, err := f.m.checkSource(t.Context(), change)
	if err != nil || b.PrivateKey != server.clientPEM {
		t.Fatalf("mounted backup setup refused: %v", err)
	}
	if err := os.Remove(keyPath); err != nil {
		t.Fatal(err)
	}
	if _, err := f.m.checkSource(t.Context(), change); err == nil || !strings.Contains(err.Error(), "mounted SSH key") {
		t.Fatal("missing mounted credential accepted")
	}
}
