package controller

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/hhftechnology/pangolin-backup-update/internal/rescueproof"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func TestScheduledQuarantineKeepsAnchorOutsideRecentSet(t *testing.T) {
	root := t.TempDir()
	opts := StageArchiveOptions{
		ID: "manual", StageDirectory: filepath.Join(root, "work"), VaultDirectory: filepath.Join(root, "vault"),
		SQLiteSourceDirectory: filepath.Join(root, "source"), StackStageDirectory: filepath.Join(root, "bundle"),
		RetentionScopeID: "schedule-retention", RetentionKeep: "1", RetentionQuarantine: "1",
	}
	for _, path := range []string{opts.StageDirectory, opts.VaultDirectory, filepath.Join(opts.SQLiteSourceDirectory, "config", "db"), filepath.Join(opts.StackStageDirectory, "config")} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for path, content := range map[string]string{
		"compose.yaml":      "services:\n  pangolin:\n    image: fosrl/pangolin:1.28.3\n",
		"config/config.yml": "app:\n  dashboard_url: https://example.test\n",
	} {
		if err := os.WriteFile(filepath.Join(opts.StackStageDirectory, path), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	source, err := sql.Open("sqlite", filepath.Join(opts.SQLiteSourceDirectory, "config", "db", "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := source.ExecContext(t.Context(), "CREATE TABLE test_data (value TEXT); INSERT INTO test_data VALUES ('test')"); err != nil {
		t.Fatal(err)
	}
	if err := source.Close(); err != nil {
		t.Fatal(err)
	}
	key, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	opts.Recipient = key.Recipient().String()
	public, signer, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	opts.RecoveryVerifier = hex.EncodeToString(public)
	statePath := filepath.Join(root, "controller", "state.sqlite")
	db, err := state.Open(statePath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if db == nil {
			return
		}
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	now := time.Now().UTC()
	makeSchedule := func() *BackupSchedule {
		t.Helper()
		schedule, err := NewBackupSchedule(BackupScheduleOptions{LegacyDailyUTC: now.Format("15:04"), AutoQuarantine: true})
		if err != nil {
			t.Fatal(err)
		}
		archive, err := configureStageArchive(&settingsEndpoints{origin: inventoryOrigin, db: db}, db, opts)
		if err != nil {
			t.Fatal(err)
		}
		if err := schedule.configure(archive); err != nil {
			t.Fatal(err)
		}
		return schedule
	}
	schedule := makeSchedule()
	digests := make(map[string]string)
	for _, id := range []string{"oldest", "other-old", "anchor"} {
		content := []byte("isolated backup " + id)
		sum := sha256.Sum256(content)
		digests[id] = hex.EncodeToString(sum[:])
		if err := os.WriteFile(filepath.Join(opts.VaultDirectory, id+".age"), content, 0600); err != nil {
			t.Fatal(err)
		}
		if err := db.ReserveScopedStageArchive(t.Context(), id, now.Add(-time.Hour), schedule.archive.scope); err != nil {
			t.Fatal(err)
		}
		if err := db.FinishStageArchive(t.Context(), id, digests[id], now.Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	nonce := sha256.Sum256([]byte("local retention test nonce"))
	challenge := rescueproof.Challenge{
		Nonce: hex.EncodeToString(nonce[:]), Scope: schedule.archive.scope, ArchiveSHA256: digests["anchor"],
		IssuedAt: now.Add(-time.Minute).Unix(), ExpiresAt: now.Add(10 * time.Minute).Unix(),
	}
	proof, err := rescueproof.Sign(challenge, signer, now)
	if err != nil {
		t.Fatal(err)
	}
	verifier := schedule.archive.verifier.fingerprint
	if err := db.IssueRecoveryChallenge(t.Context(), "anchor", verifier, challenge, now); err != nil {
		t.Fatal(err)
	}
	if err := db.RecordRecoveryReceipt(t.Context(), "anchor", verifier, proof, now); err != nil {
		t.Fatal(err)
	}
	id := schedule.dueID(now)
	if done, err := schedule.capture(t.Context(), id, now); err != nil || !done {
		t.Fatalf("scheduled backup: %t, %v", done, err)
	}
	assertLayout := func() {
		t.Helper()
		for _, name := range []string{id + ".age", "other-old.age", "anchor.age", quarantineDir + "/oldest.age"} {
			if _, err := os.Stat(filepath.Join(opts.VaultDirectory, name)); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := os.Stat(filepath.Join(opts.VaultDirectory, "oldest.age")); !os.IsNotExist(err) {
			t.Fatalf("the first and only older archive was not moved: %v", err)
		}
	}
	assertLayout()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = state.Open(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if done, err := makeSchedule().capture(t.Context(), id, now.Add(time.Second)); err != nil || !done {
		t.Fatalf("existing slot: %t, %v", done, err)
	}
	assertLayout()
}
