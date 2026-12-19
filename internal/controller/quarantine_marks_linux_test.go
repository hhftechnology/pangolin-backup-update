//go:build linux

package controller

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func TestMarkQuarantinedEntries(t *testing.T) {
	opts, db, settings := stageArchiveBase(t)
	opts.RetentionScopeID = "quarantine-marks"
	archive, err := configureStageArchive(settings, db, opts)
	if err != nil {
		t.Fatal(err)
	}
	entry := func(id string) archiveHistoryEntry {
		return archiveHistoryEntry{StageArchiveEntry: state.StageArchiveEntry{ID: id, StageArchive: state.StageArchive{Status: "sealed"}, RetentionScope: archive.scope}}
	}
	quarantine := filepath.Join(opts.VaultDirectory, quarantineDir)
	entries := []archiveHistoryEntry{entry("parked"), entry("twice"), entry("odd"), entry("live")}
	if err := archive.markQuarantinedMode(entries, true); err != nil {
		t.Fatalf("no quarantine directory yet: %v", err)
	}
	if err := os.Mkdir(quarantine, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"parked.age", "twice.age"} {
		if err := os.WriteFile(filepath.Join(quarantine, name), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(opts.VaultDirectory, "twice.age"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(quarantine, "odd.age"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := archive.markQuarantinedMode(entries, false); err != nil {
		t.Fatal(err)
	}
	if !entries[0].Quarantined || !entries[1].QuarantineFault || !entries[2].QuarantineFault || entries[3].Quarantined || entries[3].QuarantineFault {
		t.Fatalf("unexpected marks: %+v", entries)
	}
	if err := archive.markQuarantinedMode([]archiveHistoryEntry{entry("twice")}, true); err == nil {
		t.Error("strict check accepted an archive in both vault locations")
	}
	if err := archive.markQuarantinedMode([]archiveHistoryEntry{entry("odd")}, true); err == nil {
		t.Error("strict check accepted a directory in quarantine")
	}
	if err := os.Chmod(quarantine, 0755); err != nil {
		t.Fatal(err)
	}
	if err := archive.markQuarantinedMode(entries, false); err == nil {
		t.Error("accepted a quarantine directory other users can read")
	}
	archive.config.VaultDirectory = filepath.Join(opts.VaultDirectory, "absent")
	if err := archive.markQuarantinedMode(entries, false); err == nil {
		t.Error("accepted a missing vault")
	}
}
