package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/serviceinventory"
	"github.com/hhftechnology/pangolin-backup-update/internal/upstream"
)

func TestDiscoverUpdatesPublishesASnapshot(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(dir, "manifest.json")
	if err := os.WriteFile(manifest, []byte(`{"containers":["pangolin"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	var pinsSeen bool
	probe := func(_ context.Context, data []byte, pins bool) (serviceinventory.Report, error) {
		pinsSeen = pins
		if !strings.Contains(string(data), "pangolin") {
			return serviceinventory.Report{}, errors.New("manifest not passed")
		}
		return serviceinventory.Report{Services: []serviceinventory.Service{{Container: "pangolin", State: "running"}}}, nil
	}
	compare := func(_ context.Context, r serviceinventory.Report) upstream.ServiceReport {
		return upstream.ServiceReport{ObservedAt: time.Now().UTC(), Services: []upstream.ServiceRelease{
			{Container: r.Services[0].Container, Component: "Pangolin", State: "running", Status: "update_available", VersionTag: "1.28.2",
				Release: &upstream.Report{Tag: "1.28.3"}},
		}}
	}
	snapshot := filepath.Join(dir, "releases.json")
	var out bytes.Buffer
	args := []string{"--local-docker", "--verify-image-pins", "--manifest", manifest, "--snapshot-output", snapshot}
	if err := discoverUpdates(context.Background(), args, &out, probe, compare); err != nil {
		t.Fatal(err)
	}
	if !pinsSeen || !strings.Contains(out.String(), "update_available") {
		t.Fatalf("pins=%t output %s", pinsSeen, out.String())
	}
	if current, state := upstream.ReadSnapshot(snapshot, time.Now().UTC()); state != "fresh" || len(current.Services) != 1 {
		t.Fatalf("snapshot %s %+v", state, current)
	}

	failing := func(context.Context, []byte, bool) (serviceinventory.Report, error) {
		return serviceinventory.Report{}, errors.New("docker unavailable")
	}
	if err := discoverUpdates(context.Background(), []string{"--local-docker", "--manifest", manifest}, &out, failing, compare); err == nil {
		t.Fatal("probe failure ignored")
	}
	for name, args := range map[string][]string{
		"no local docker":   {"--manifest", manifest},
		"relative snapshot": {"--local-docker", "--manifest", manifest, "--snapshot-output", "releases.json"},
		"missing manifest":  {"--local-docker", "--manifest", filepath.Join(dir, "none")},
	} {
		if err := discoverUpdates(context.Background(), args, &out, probe, compare); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := discoverUpdates(cancelled, []string{"--local-docker", "--manifest", manifest}, &out, probe, compare); err == nil {
		t.Fatal("cancelled discovery succeeded")
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := discoverUpdates(context.Background(), args, &out, probe, compare); err == nil {
		t.Fatal("published into a shared directory")
	}
}
