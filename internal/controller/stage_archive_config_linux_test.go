//go:build linux

package controller

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func stageArchiveBase(t *testing.T) (StageArchiveOptions, *state.Store, *settingsEndpoints) {
	t.Helper()
	key, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	opts := StageArchiveOptions{
		ID: "manual", Recipient: key.Recipient().String(),
		StageDirectory: t.TempDir(), VaultDirectory: t.TempDir(), SQLiteSourceDirectory: t.TempDir(), StackStageDirectory: t.TempDir(),
	}
	for _, dir := range []string{opts.StageDirectory, opts.VaultDirectory, opts.SQLiteSourceDirectory, opts.StackStageDirectory} {
		if err := os.Chmod(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	db, err := state.Open(filepath.Join(t.TempDir(), "private", "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return opts, db, &settingsEndpoints{origin: inventoryOrigin, db: db}
}

func TestConfigureStageArchiveRejectsBadSettings(t *testing.T) {
	public, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	verifier := hex.EncodeToString(public)
	cases := map[string]struct {
		change func(*StageArchiveOptions)
		want   string
	}{
		"scheduled id":         {func(o *StageArchiveOptions) { o.ID = "scheduled-pangolin-20261219" }, "requires a stage ID"},
		"bad recipient":        {func(o *StageArchiveOptions) { o.Recipient = "age1notakey" }, "requires a stage ID"},
		"archive size word":    {func(o *StageArchiveOptions) { o.MaxArchiveMB = "big" }, "PABU_MAX_ARCHIVE_MB"},
		"archive size zero":    {func(o *StageArchiveOptions) { o.MaxArchiveMB = "0" }, "PABU_MAX_ARCHIVE_MB"},
		"archive size padded":  {func(o *StageArchiveOptions) { o.MaxArchiveMB = "064" }, "PABU_MAX_ARCHIVE_MB"},
		"archive size too big": {func(o *StageArchiveOptions) { o.MaxArchiveMB = "4096" }, "PABU_MAX_ARCHIVE_MB"},
		"capture too short":    {func(o *StageArchiveOptions) { o.CaptureTimeout = "1s" }, "PABU_CAPTURE_TIMEOUT"},
		"capture not duration": {func(o *StageArchiveOptions) { o.CaptureTimeout = "soon" }, "PABU_CAPTURE_TIMEOUT"},
		"stack age too short":  {func(o *StageArchiveOptions) { o.StackStageMaxAge = "1s" }, "PABU_STACK_STAGE_MAX_AGE"},
		"stack age too long":   {func(o *StageArchiveOptions) { o.StackStageMaxAge = "10000h" }, "PABU_STACK_STAGE_MAX_AGE"},
		"quarantine no verifier": {func(o *StageArchiveOptions) {
			o.RetentionScopeID, o.RetentionQuarantine = "scope", "1"
		}, "retention quarantine"},
		"quarantine bad value": {func(o *StageArchiveOptions) {
			o.RetentionScopeID, o.RecoveryVerifier, o.RetentionQuarantine = "scope", verifier, "yes"
		}, "retention quarantine"},
		"delete without quarantine": {func(o *StageArchiveOptions) {
			o.RetentionScopeID, o.RecoveryVerifier, o.AllowQuarantineDelete = "scope", verifier, "1"
		}, "audited quarantine deletion"},
		"export without scope": {func(o *StageArchiveOptions) { o.AllowEncryptedExport = "1" }, "encrypted export"},
		"export bad value": {func(o *StageArchiveOptions) {
			o.RetentionScopeID, o.AllowEncryptedExport = "scope", "true"
		}, "encrypted export"},
		"mailbox relative": {func(o *StageArchiveOptions) {
			o.RetentionScopeID, o.RescueMailbox = "scope", "mailbox"
		}, "rescue staging worker"},
		"mailbox without scope": {func(o *StageArchiveOptions) { o.RescueMailbox = "/run/pabu/mailbox" }, "rescue staging worker"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			opts, db, settings := stageArchiveBase(t)
			c.change(&opts)
			if _, err := configureStageArchive(settings, db, opts); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want %q", err, c.want)
			}
		})
	}
	t.Run("no durable state", func(t *testing.T) {
		opts, _, settings := stageArchiveBase(t)
		if _, err := configureStageArchive(settings, nil, opts); err == nil || !strings.Contains(err.Error(), "durable controller state") {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("no origin", func(t *testing.T) {
		opts, db, settings := stageArchiveBase(t)
		settings.origin = ""
		if _, err := configureStageArchive(settings, db, opts); err == nil {
			t.Fatal("archive without a controller origin was accepted")
		}
	})
}

func TestConfigureStageArchiveAppliesLimits(t *testing.T) {
	opts, db, settings := stageArchiveBase(t)
	opts.MaxArchiveMB, opts.CaptureTimeout, opts.StackStageMaxAge = "64", "90s", "2h"
	e, err := configureStageArchive(settings, db, opts)
	if err != nil {
		t.Fatal(err)
	}
	if e.maxArchiveBytes() != 64<<20 || e.maxCiphertextBytes() != 72<<20 || e.effectiveCaptureTimeout() != 90*time.Second || e.stackMaxAge != 2*time.Hour {
		t.Fatalf("limits not applied: %d %s %s", e.maxArchiveBytes(), e.effectiveCaptureTimeout(), e.stackMaxAge)
	}
	var none *stagedArchiveEndpoints
	if none.maxArchiveBytes() != maxStagedArchiveBytes || none.effectiveCaptureTimeout() != defaultCaptureTimeout || none.extDB() != nil {
		t.Fatal("nil endpoints did not fall back to defaults")
	}
	empty, err := configureStageArchive(settings, db, StageArchiveOptions{})
	if err != nil || empty.config.ID != "" {
		t.Fatalf("empty options: %v", err)
	}
	if id, err := empty.currentManualStageID(context.Background()); id != "" || err != nil {
		t.Fatalf("disabled archive has a stage id %q %v", id, err)
	}
	if id, err := e.currentManualStageID(context.Background()); id != "manual" || err != nil {
		t.Fatalf("manual stage id %q %v", id, err)
	}
}

func TestLedgerSnapshotExport(t *testing.T) {
	opts, db, settings := stageArchiveBase(t)
	opts.LedgerExport = "1"
	e, err := configureStageArchive(settings, db, opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.ReserveStageArchive(t.Context(), "manual", time.Now()); err != nil {
		t.Fatal(err)
	}
	e.exportLedgerSnapshot(t.Context())
	target := filepath.Join(opts.VaultDirectory, "ledger-latest.json.age")
	info, err := os.Stat(target)
	if err != nil || info.Size() == 0 {
		t.Fatalf("ledger snapshot not written: %v", err)
	}
	if _, err := os.Stat(target + ".tmp"); !os.IsNotExist(err) {
		t.Fatal("temporary ledger left behind")
	}
	entries, err := os.ReadDir(opts.StageDirectory)
	if err != nil || len(entries) != 0 {
		t.Fatalf("ledger workspace left in the stage: %v %v", entries, err)
	}

	// Without the opt-in nothing is written.
	opts2, db2, settings2 := stageArchiveBase(t)
	off, err := configureStageArchive(settings2, db2, opts2)
	if err != nil {
		t.Fatal(err)
	}
	off.exportLedgerSnapshot(t.Context())
	if _, err := os.Stat(filepath.Join(opts2.VaultDirectory, "ledger-latest.json.age")); !os.IsNotExist(err) {
		t.Fatal("ledger written without opt-in")
	}
	// An unwritable stage is skipped quietly.
	opts.StageDirectory = filepath.Join(opts.StageDirectory, "missing")
	e.config.StageDirectory = opts.StageDirectory
	before, _ := os.ReadFile(target)
	e.exportLedgerSnapshot(t.Context())
	after, _ := os.ReadFile(target)
	if string(before) != string(after) {
		t.Fatal("failed export replaced the previous snapshot")
	}
}
