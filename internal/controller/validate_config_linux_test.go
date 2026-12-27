package controller

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"filippo.io/age"
	"github.com/hhftechnology/pangolin-backup-update/internal/notices"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

// savedWorkerState makes a private state folder whose saved worker settings
// hold config, as Settings saves them.
func savedWorkerState(t *testing.T, config workerConfig) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "controller.sqlite")
	drafts, err := notices.OpenNotificationDrafts(file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = drafts.Close() }()
	raw, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := drafts.SaveWorkers(raw); err != nil {
		t.Fatal(err)
	}
	return file
}

func savedSSHBackup(t *testing.T) workerConfig {
	t.Helper()
	id, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	version := "1.14.1"
	return workerConfig{Version: &version, Backup: &remoteSource{
		Host: state.Host{ID: 1, IP: "203.0.113.10", SSHPort: 22, SSHUser: "pabu", HostKeyFingerprint: "SHA256:" + strings.Repeat("a", 43)},
		ID:   "ssh-daily", Recipient: id.Recipient().String(), Time: "02:30", Timezone: "Asia/Kolkata",
	}}
}

func listNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// A daily SSH backup saved in Settings takes its time and archive folders
// from the saved source, so environment safety settings that need them
// (retries, archive size) must pass the config check exactly as they pass
// startup. The check reads the saved settings without changing the state
// folder.
func TestValidateUsesSavedWorkerSettings(t *testing.T) {
	file := savedWorkerState(t, savedSSHBackup(t))
	opts := ManagedOptions{StatePath: file}
	opts.Inventory.StageArchive.MaxArchiveMB = "128"
	before := listNames(t, filepath.Dir(file))
	if err := ValidateManagedOptions(files, Overview{}, secret, "", opts); err != nil {
		t.Fatalf("archive size with a saved SSH backup refused: %v", err)
	}
	opts.Schedule.MaxRetries = 3
	if err := ValidateManagedOptions(files, Overview{}, secret, "", opts); err != nil {
		t.Fatalf("retries with a saved SSH backup refused: %v", err)
	}
	opts.Version = "latest" // The saved version replaces it.
	if err := ValidateManagedOptions(files, Overview{}, secret, "", opts); err != nil {
		t.Fatalf("saved version not used: %v", err)
	}
	if after := listNames(t, filepath.Dir(file)); strings.Join(after, ",") != strings.Join(before, ",") {
		t.Fatalf("validation changed the state folder: %v -> %v", before, after)
	}
	// Startup accepts the same configuration.
	db, err := state.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	drafts, err := notices.OpenNotificationDrafts(file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = drafts.Close() }()
	started := opts
	started.Inventory.NotificationDrafts = drafts
	m, err := NewManaged(t.Context(), fstest.MapFS{"index.html": {Data: []byte("fixture")}}, Overview{}, secret, "", db, started)
	if err != nil {
		t.Fatalf("startup refused what the check accepted: %v", err)
	}
	m.Close()
	// The safety settings are still checked against the saved source.
	opts.Inventory.StageArchive.MaxArchiveMB = "lots"
	if err := ValidateManagedOptions(files, Overview{}, secret, "", opts); err == nil || !strings.Contains(err.Error(), "PABU_MAX_ARCHIVE_MB") {
		t.Fatalf("bad archive size with a saved source: %v", err)
	}
	opts.Inventory.StageArchive.MaxArchiveMB = ""
	opts.Schedule.MaxRetries = 50
	if err := ValidateManagedOptions(files, Overview{}, secret, "", opts); err == nil || !strings.Contains(err.Error(), "PABU_BACKUP_MAX_RETRIES") {
		t.Fatalf("bad retries with a saved source: %v", err)
	}
}

// Saved settings the controller cannot read stop the check as they stop
// startup, instead of being replaced by the environment.
func TestValidateRefusesUnreadableSavedSettings(t *testing.T) {
	file := savedWorkerState(t, savedSSHBackup(t))
	if err := os.Chmod(filepath.Dir(file), 0750); err != nil {
		t.Fatal(err)
	}
	opts := ManagedOptions{StatePath: file}
	if err := ValidateManagedOptions(files, Overview{}, secret, "", opts); err == nil || err.Error() != "private worker settings unavailable" {
		t.Fatalf("unreadable private settings: %v", err)
	}
	if err := os.Chmod(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	bad := savedWorkerState(t, workerConfig{})
	drafts, err := notices.OpenNotificationDrafts(bad)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = drafts.Close() }()
	if err := drafts.SaveWorkers([]byte("{broken")); err != nil {
		t.Fatal(err)
	}
	if err := ValidateManagedOptions(files, Overview{}, secret, "", ManagedOptions{StatePath: bad}); err == nil || err.Error() != "invalid saved worker settings" {
		t.Fatalf("broken saved settings: %v", err)
	}
	// An open store passed in is used as it is.
	opts = ManagedOptions{StatePath: bad, Inventory: InventoryOptions{NotificationDrafts: drafts}}
	if err := ValidateManagedOptions(files, Overview{}, secret, "", opts); err == nil {
		t.Fatal("broken saved settings accepted through an open store")
	}
}
