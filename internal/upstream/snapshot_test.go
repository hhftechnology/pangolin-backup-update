package upstream

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReleaseSnapshotReadPublishAndExpire(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "releases.json")
	now := time.Now().UTC()
	report := ServiceReport{ObservedAt: now, Services: []ServiceRelease{
		{Container: "pangolin", Component: "Pangolin", ImageID: "not-serialized", State: "running", Status: "update_available", VersionTag: "1.28.2",
			Release: &Report{Tag: "1.28.3", ReleaseURL: "not-serialized"}},
		{Container: "crowdsec", State: "unavailable", Status: "not_running"},
	}}
	if _, got := ReadSnapshot(path, now); got != "waiting" {
		t.Fatalf("first state: %s", got)
	}
	if err := PublishSnapshot(path, report); err != nil {
		t.Fatal(err)
	}
	if current, got := ReadSnapshot(path, now); got != "fresh" || len(current.Services) != 2 ||
		current.Services[0].StableTag != "1.28.3" || current.Services[1].Status != "observation_unavailable" {
		t.Fatalf("fresh snapshot: %+v %s", current, got)
	}
	raw, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(raw), "not-serialized") {
		t.Fatalf("snapshot has non-display fields: %v", err)
	}
	if stale, got := ReadSnapshot(path, now.Add(snapshotLifetime)); got != "stale" || len(stale.Services) > 0 || stale.ObservedAt.IsZero() {
		t.Fatalf("stale snapshot leaked rows or lost age: %+v %s", stale, got)
	}
	report.ObservedAt = now.Add(2 * time.Minute)
	if err := PublishSnapshot(path, report); err != nil {
		t.Fatal(err)
	}
	if _, got := ReadSnapshot(path, now); got != "unavailable" {
		t.Fatalf("accepted future time: %s", got)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if err := PublishSnapshot(path, report); err == nil {
		t.Fatal("replaced nonprivate target")
	}
	if _, got := ReadSnapshot(path, report.ObservedAt); got != "unavailable" {
		t.Fatalf("read nonprivate snapshot: %s", got)
	}
}

func TestReleaseSnapshotRejectsInvalidAndSymlink(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "snapshot.json")
	now := time.Now().UTC()
	for _, data := range []string{
		`{"schema":1,"schema":1,"observedAt":"2026-12-17T20:40:00Z","services":[]}`,
		`{"schema":1,"observedAt":"2026-12-17T20:40:00Z","services":[{"name":"one","status":"not_running","imageId":"hidden"}]}`,
		`{"schema":1,"observedAt":"2026-12-17T20:40:00Z","services":[{"name":"one","component":"Pangolin","status":"current","configuredTag":"1.0.0","stableTag":"2.0.0"}]}`,
		strings.Repeat(" ", snapshotMax+1),
	} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if snapshot, got := ReadSnapshot(path, now); got != "unavailable" || len(snapshot.Services) != 0 {
			t.Fatalf("accepted malformed observation: %s", got)
		}
	}
	report := ServiceReport{ObservedAt: now, Services: []ServiceRelease{{Container: "one", State: "exited", Status: "not_running"}}}
	if err := PublishSnapshot(path, report); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(dir, "alias.json")
	if err := os.Symlink(path, alias); err != nil {
		t.Skipf("cannot create test symlink: %v", err)
	}
	if _, got := ReadSnapshot(alias, now); got != "unavailable" {
		t.Fatalf("read symlink: %s", got)
	}
	if err := PublishSnapshot(alias, report); err == nil {
		t.Fatal("replaced symlink")
	}
	if _, got := ReadSnapshot(path, now); got != "fresh" {
		t.Fatal("original observation was changed")
	}
}
