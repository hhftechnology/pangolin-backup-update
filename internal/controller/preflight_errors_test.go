package controller

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/hostssh"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func TestHostPreflightErrorMapping(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "lab_key"), []byte("key material"), 0600); err != nil {
		t.Fatal(err)
	}
	h, e := inventoryFixture(t, InventoryOptions{EnrollmentsJSON: fixtureEnrollment, SSHSecretDirectory: dir})
	p := fixtureHost()
	p.IP, p.CredentialRef = "100.64.7.90", "lab_key"
	assertDecoded[state.Host](t, inventoryRequest(t, h, "POST", "/hosts", p, inventoryOrigin, true), 201)
	plain := fixtureHost()
	plain.Name, plain.IP = "Plain", "93.184.216.35"
	assertDecoded[state.Host](t, inventoryRequest(t, h, "POST", "/hosts", plain, inventoryOrigin, true), 201)
	post := func(path string) int {
		return inventoryRequest(t, h, "POST", path, nil, inventoryOrigin, true).Code
	}
	for err, want := range map[error]int{
		fmt.Errorf("wrapped: %w", hostssh.ErrHostKey): http.StatusBadGateway,
		context.DeadlineExceeded:                      http.StatusGatewayTimeout,
		fmt.Errorf("wrapped: %w", hostssh.ErrConfig):  http.StatusServiceUnavailable,
	} {
		e.preflight = func(context.Context, hostssh.Config) (hostssh.Report, error) { return hostssh.Report{}, err }
		if code := post("/hosts/1/preflight"); code != want {
			t.Errorf("%v: got %d, want %d", err, code, want)
		}
	}
	if code := post("/hosts/2/preflight"); code != http.StatusConflict {
		t.Fatalf("host without enrollment returned %d", code)
	}
	if code := post("/hosts/99/preflight"); code != http.StatusNotFound {
		t.Fatalf("missing host returned %d", code)
	}
	e.sshSlot <- struct{}{}
	if code := post("/hosts/1/preflight"); code != http.StatusTooManyRequests {
		t.Fatalf("busy preflight returned %d", code)
	}
	<-e.sshSlot
	if err := os.Remove(filepath.Join(dir, "lab_key")); err != nil {
		t.Fatal(err)
	}
	e.preflight = func(context.Context, hostssh.Config) (hostssh.Report, error) {
		return hostssh.Report{Version: 1, Project: "pangolin", Ports: []hostssh.Listener{}}, nil
	}
	if code := post("/hosts/1/preflight"); code != http.StatusServiceUnavailable {
		t.Fatalf("missing key returned %d", code)
	}
}
