package controller

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/hostssh"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

type pairedPreflight struct {
	h        http.Handler
	e        *inventoryEndpoints
	keys     string
	src, dst state.Host
}

func newPairedPreflight(t *testing.T) pairedPreflight {
	t.Helper()
	const destPin = "SHA256:BAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	dir := t.TempDir()
	for _, ref := range []string{"lab_key", "fixture_dest"} {
		if err := os.WriteFile(filepath.Join(dir, ref), []byte("fixture-key-material"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	h, e := inventoryFixture(t, InventoryOptions{SSHSecretDirectory: dir, EnrollmentsJSON: strings.TrimSuffix(fixtureEnrollment, "}") +
		`,"fixture_dest":{"address":"100.64.7.91:22","sshUser":"pabu","hostKeyFingerprint":"` + destPin + `"}}`})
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
	return pairedPreflight{h: h, e: e, keys: dir, src: source, dst: dest}
}

func (p pairedPreflight) run(t *testing.T, revision int64) *httptest.ResponseRecorder {
	t.Helper()
	return inventoryRequest(t, p.h, http.MethodPost, "/rehearsal-draft/preflight", map[string]int64{"revision": revision}, inventoryOrigin, true)
}

func TestRehearsalPreflightNoticesChangesDuringProbe(t *testing.T) {
	p := newPairedPreflight(t)
	ok := func(context.Context, hostssh.Config) (hostssh.Report, error) {
		return hostssh.Report{Version: 1, Project: "pangolin"}, nil
	}
	p.e.preflight = ok
	assertStatus(t, p.run(t, 0), 400)

	p.e.sshSlot <- struct{}{}
	assertStatus(t, p.run(t, 1), 429)
	<-p.e.sshSlot

	// A host edited while the second host is probed invalidates both readings.
	p.e.preflight = func(ctx context.Context, cfg hostssh.Config) (hostssh.Report, error) {
		if cfg.Address == "100.64.7.91:22" {
			changed := p.src
			changed.Name = "Renamed origin"
			if _, err := p.e.db.PutHost(ctx, changed); err != nil {
				t.Error(err)
			}
		}
		return hostssh.Report{Version: 1, Project: "pangolin"}, nil
	}
	if rec := p.run(t, 1); rec.Code != 409 {
		t.Fatalf("host change during preflight answered %d: %s", rec.Code, rec.Body)
	}

	// A Compose project rename during the probe is caught as well.
	p = newPairedPreflight(t)
	p.e.preflight = func(ctx context.Context, cfg hostssh.Config) (hostssh.Report, error) {
		if cfg.Address == "100.64.7.91:22" {
			if _, err := p.e.db.(*state.Store).Put(ctx, state.Settings{Project: "renamed", BackupDirectory: "/data/backups"}); err != nil {
				t.Error(err)
			}
		}
		return hostssh.Report{Version: 1, Project: "pangolin"}, nil
	}
	if rec := p.run(t, 1); rec.Code != 409 || !strings.Contains(rec.Body.String(), "Compose project") {
		t.Fatalf("project change during preflight answered %d: %s", rec.Code, rec.Body)
	}
}

func TestRehearsalPreflightReportsProbeFailures(t *testing.T) {
	p := newPairedPreflight(t)
	for name, c := range map[string]struct {
		err    error
		status int
	}{
		"host key": {fmt.Errorf("probe: %w", hostssh.ErrHostKey), 502},
		"timeout":  {fmt.Errorf("probe: %w", context.DeadlineExceeded), 504},
		"bad key":  {fmt.Errorf("probe: %w", hostssh.ErrConfig), 503},
	} {
		p.e.preflight = func(context.Context, hostssh.Config) (hostssh.Report, error) { return hostssh.Report{}, c.err }
		if rec := p.run(t, 1); rec.Code != c.status {
			t.Errorf("%s: answered %d, want %d", name, rec.Code, c.status)
		}
	}
	p.e.preflight = func(context.Context, hostssh.Config) (hostssh.Report, error) {
		t.Error("probed a host without its mounted key")
		return hostssh.Report{}, nil
	}
	if err := os.Remove(filepath.Join(p.keys, "lab_key")); err != nil {
		t.Fatal(err)
	}
	assertStatus(t, p.run(t, 1), 503)
}
