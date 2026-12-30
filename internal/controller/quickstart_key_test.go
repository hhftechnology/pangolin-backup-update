package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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

// quickstartKey writes the fake server's client key where the guided installer
// mounts it and returns the directory, the key path and the enrollment JSON.
func quickstartKey(t *testing.T, server *fakeSSH) (dir, keyPath, enrollments string) {
	t.Helper()
	dir = t.TempDir()
	keyPath = filepath.Join(dir, "quickstart")
	if err := os.WriteFile(keyPath, []byte(server.clientPEM), 0600); err != nil {
		t.Fatal(err)
	}
	enrollments = fmt.Sprintf(`{"quickstart":{"address":"10.10.10.2:22","sshUser":"pabu","hostKeyFingerprint":%q}}`, server.fingerprint)
	return dir, keyPath, enrollments
}

func quickstartHost(server *fakeSSH) state.Host {
	return state.Host{Name: "Pangolin", Role: "source", IP: "10.10.10.2", SSHPort: 22, SSHUser: "pabu",
		HostKeyFingerprint: server.fingerprint, CredentialRef: "quickstart"}
}

func quickstartManaged(t *testing.T, dir, enrollments string) *managedFixture {
	t.Helper()
	return newManagedFixture(t, func(o *ManagedOptions) {
		o.Inventory.EnrollmentsJSON = enrollments
		o.Inventory.SSHSecretDirectory = dir
		o.backupTransport = func(_ context.Context, _ *remoteSource, cmd string, w io.Writer) error {
			switch cmd {
			case hostcheck.Command():
				_, err := io.WriteString(w, readyHostFacts)
				return err
			case probeSQLite:
				_, err := io.WriteString(w, "ready\n")
				return err
			}
			return errors.New("unexpected command")
		}
	})
}

func TestMountedHostKeyNeedsExactEnrollment(t *testing.T) {
	server := newFakeSSH(t, probeAnswer(readyHostFacts))
	dir, _, raw := quickstartKey(t, server)
	h, e := inventoryFixture(t, InventoryOptions{EnrollmentsJSON: raw, SSHSecretDirectory: dir})
	e.settings.canonicalOrigin = inventoryOrigin
	p := fixtureHost()
	p.IP, p.CredentialRef, p.HostKeyFingerprint = "10.10.10.2", "quickstart", server.fingerprint
	host := assertDecoded[state.Host](t, inventoryRequest(t, h, "POST", "/hosts", p, inventoryOrigin, true), 201)

	key, err := mountedHostKey(host, e.enrollments, dir)
	if err != nil || string(key) != server.clientPEM {
		t.Fatalf("mounted key not loaded: %v", err)
	}
	clear(key)
	for name, change := range map[string]func(*state.Host){
		"address":     func(h *state.Host) { h.IP = "10.10.10.3" },
		"port":        func(h *state.Host) { h.SSHPort = 2222 },
		"user":        func(h *state.Host) { h.SSHUser = "root" },
		"fingerprint": func(h *state.Host) { h.HostKeyFingerprint = fixturePin },
		"no ref":      func(h *state.Host) { h.CredentialRef = "" },
		"other ref":   func(h *state.Host) { h.CredentialRef = "other" },
	} {
		changed := host
		change(&changed)
		if _, err := mountedHostKey(changed, e.enrollments, dir); !errors.Is(err, errNoMountedEnrollment) {
			t.Errorf("%s: got %v, want errNoMountedEnrollment", name, err)
		}
	}
	if _, err := mountedHostKey(host, e.enrollments, t.TempDir()); err == nil || errors.Is(err, errNoMountedEnrollment) {
		t.Fatalf("missing key file reported as %v", err)
	}
}

func TestPrerequisitesUseMountedKey(t *testing.T) {
	server := newFakeSSH(t, probeAnswer(readyHostFacts))
	redirectDial(t, server)
	dir, keyPath, raw := quickstartKey(t, server)

	t.Run("refused from a public address", func(t *testing.T) {
		h, e := inventoryFixture(t, InventoryOptions{EnrollmentsJSON: raw, SSHSecretDirectory: dir})
		e.settings.canonicalOrigin = inventoryOrigin
		p := fixtureHost()
		p.IP, p.CredentialRef, p.HostKeyFingerprint = "10.10.10.2", "quickstart", server.fingerprint
		host := assertDecoded[state.Host](t, inventoryRequest(t, h, "POST", "/hosts", p, inventoryOrigin, true), 201)
		path := fmt.Sprintf("/hosts/%d/prerequisites", host.ID)
		body := map[string]any{"revision": host.Revision, "privateKey": ""}
		assertStatus(t, inventoryRequest(t, h, "POST", path, body, inventoryOrigin, true), 403)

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
		if strings.Contains(recorder.Body.String(), "PRIVATE KEY") {
			t.Fatal("mounted key echoed")
		}
	})

	f := quickstartManaged(t, dir, raw)
	host, err := f.db.PutHost(t.Context(), quickstartHost(server))
	if err != nil {
		t.Fatal(err)
	}
	path := "hosts/" + itoa(host.ID) + "/prerequisites"

	t.Run("mounted key signs in without an upload", func(t *testing.T) {
		out := f.call("POST", path, map[string]any{"revision": host.Revision}, 200)
		if strings.Contains(out, "PRIVATE KEY") {
			t.Fatal("mounted key echoed")
		}
	})

	t.Run("an enrollment mismatch is a conflict, not an unreadable key", func(t *testing.T) {
		moved := quickstartHost(server)
		moved.Name, moved.IP = "Moved", "10.10.10.3"
		other, err := f.db.PutHost(t.Context(), moved)
		if err != nil {
			t.Fatal(err)
		}
		otherPath := "hosts/" + itoa(other.ID) + "/prerequisites"
		out := f.call("POST", otherPath, map[string]any{"revision": other.Revision}, 409)
		if !strings.Contains(out, "does not match that enrollment") {
			t.Fatalf("unexpected refusal %s", out)
		}
		// A key chosen for this one check still works for that host.
		f.call("POST", otherPath, map[string]any{"revision": other.Revision, "privateKey": server.clientPEM}, 200)
	})

	t.Run("a missing key file is reported as unavailable", func(t *testing.T) {
		if err := os.Rename(keyPath, keyPath+".moved"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Rename(keyPath+".moved", keyPath) })
		out := f.call("POST", path, map[string]any{"revision": host.Revision}, 503)
		if !strings.Contains(out, "Could not read the mounted SSH key") {
			t.Fatalf("unexpected refusal %s", out)
		}
		// A key chosen for this one check is used ahead of the mounted key.
		f.call("POST", path, map[string]any{"revision": host.Revision, "privateKey": server.clientPEM}, 200)
	})
}

func TestBackupActivationUsesMountedKey(t *testing.T) {
	server := newFakeSSH(t, probeAnswer(readyHostFacts))
	dir, keyPath, raw := quickstartKey(t, server)
	f := quickstartManaged(t, dir, raw)
	host, err := f.db.PutHost(t.Context(), quickstartHost(server))
	if err != nil {
		t.Fatal(err)
	}
	change := workerChange{HostID: host.ID, HostRevision: host.Revision, Recipient: generateRecoveryRecipient(t, f)}
	b, err := f.m.checkSource(t.Context(), change)
	if err != nil || b.PrivateKey != server.clientPEM {
		t.Fatalf("mounted backup setup refused: %v", err)
	}

	t.Run("an uploaded key wins over the mounted key", func(t *testing.T) {
		uploaded := change
		uploaded.PrivateKey = server.clientPEM + "\n"
		b, err := f.m.checkSource(t.Context(), uploaded)
		if err != nil || b.PrivateKey != uploaded.PrivateKey {
			t.Fatalf("uploaded key not used: %v", err)
		}
	})

	t.Run("a missing mounted key is refused", func(t *testing.T) {
		if err := os.Remove(keyPath); err != nil {
			t.Fatal(err)
		}
		if _, err := f.m.checkSource(t.Context(), change); err == nil || !strings.Contains(err.Error(), "mounted SSH key") {
			t.Fatalf("missing mounted credential accepted: %v", err)
		}
	})
}
