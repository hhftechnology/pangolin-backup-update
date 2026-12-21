package upstream

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSnapshotValidation(t *testing.T) {
	at := time.Now().UTC()
	pin := "sha256:" + strings.Repeat("a", 64)
	row := func(change func(*SnapshotService)) Snapshot {
		s := SnapshotService{Name: "pangolin", Component: "Pangolin", ConfiguredTag: "1.28.2", StableTag: "1.28.3", Status: "update_available"}
		if change != nil {
			change(&s)
		}
		return Snapshot{Schema: 1, ObservedAt: at, Services: []SnapshotService{s}}
	}
	if !row(nil).valid() {
		t.Fatal("valid snapshot refused")
	}
	for name, ok := range map[string]bool{
		"matched pin":  row(func(s *SnapshotService) { s.LocalPinState, s.LocalPinDigest = "matched", pin }).valid(),
		"rate limited": row(func(s *SnapshotService) { s.Status, s.StableTag = "rate_limited", "" }).valid(),
		"not running": row(func(s *SnapshotService) {
			s.Status, s.StableTag, s.ConfiguredTag, s.Component = "not_running", "", "", ""
		}).valid(),
		"not confirmed": row(func(s *SnapshotService) { s.LocalPinState = "not_confirmed" }).valid(),
	} {
		if !ok {
			t.Errorf("%s refused", name)
		}
	}
	for name, s := range map[string]Snapshot{
		"schema":            {Schema: 2, ObservedAt: at, Services: row(nil).Services},
		"no time":           {Schema: 1, Services: row(nil).Services},
		"no services":       {Schema: 1, ObservedAt: at},
		"duplicate name":    {Schema: 1, ObservedAt: at, Services: append(row(nil).Services, row(nil).Services...)},
		"bad name":          row(func(s *SnapshotService) { s.Name = "-bad name" }),
		"bad component":     row(func(s *SnapshotService) { s.Component = "Redis" }),
		"pin without hash":  row(func(s *SnapshotService) { s.LocalPinState = "matched" }),
		"pin bad hash":      row(func(s *SnapshotService) { s.LocalPinState, s.LocalPinDigest = "matched", "sha256:abc" }),
		"digest on unknown": row(func(s *SnapshotService) { s.LocalPinState, s.LocalPinDigest = "unavailable", pin }),
		"bad pin state":     row(func(s *SnapshotService) { s.LocalPinState = "perhaps" }),
		"wrong comparison":  row(func(s *SnapshotService) { s.Status = "current" }),
		"bad stable tag":    row(func(s *SnapshotService) { s.StableTag = "latest" }),
		"limited with tag":  row(func(s *SnapshotService) { s.Status = "rate_limited" }),
		"unsupported tag":   row(func(s *SnapshotService) { s.Status, s.StableTag = "unsupported_image", "" }),
		"unknown status":    row(func(s *SnapshotService) { s.Status = "exploded" }),
	} {
		if s.valid() {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestSnapshotFileChecks(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "releases.json")
	now := time.Now().UTC()
	write := func(body string, mode os.FileMode) {
		t.Helper()
		_ = os.Remove(path)
		if err := os.WriteFile(path, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"schema":1}`, 0600)
	if _, got := ReadSnapshot(path, now); got != "unavailable" {
		t.Fatalf("invalid document: %s", got)
	}
	write(strings.Repeat(" ", snapshotMax+1), 0600)
	if _, got := ReadSnapshot(path, now); got != "unavailable" {
		t.Fatalf("oversized document: %s", got)
	}
	if _, got := ReadSnapshot("relative.json", now); got != "unavailable" {
		t.Fatalf("relative path: %s", got)
	}
	if err := PublishSnapshot("relative.json", ServiceReport{}); err == nil {
		t.Fatal("published to a relative path")
	}
	if err := PublishSnapshot(path, ServiceReport{ObservedAt: now}); err == nil {
		t.Fatal("published an empty snapshot")
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if _, got := ReadSnapshot(path, now); got != "unavailable" {
		t.Fatalf("shared directory: %s", got)
	}
}
