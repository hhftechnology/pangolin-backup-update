//go:build linux

package rescueboot

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filippo.io/age"
	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
)

// encryptedBundle seals a minimal Pangolin SQLite recovery bundle holding one
// account, and returns the archive path, identity, archive and account digests.
func encryptedBundle(t *testing.T) (archive, identity, digest, account string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "compose")
	file := filepath.Join(root, "config", "db", "db.sqlite")
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", file)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA journal_mode = DELETE; CREATE TABLE "user" (id TEXT PRIMARY KEY); INSERT INTO "user" VALUES ('admin-account')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(t.TempDir(), "private")
	if err := os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(parent, "stage")
	if err := backup.StagePangolinSQLite(t.Context(), root, stage); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"compose.yaml": "services: {}\n", "config/config.yml": "app: {}\n"} {
		if err := os.WriteFile(filepath.Join(stage, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	key, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	archive = filepath.Join(parent, "bundle.age")
	digest, err = backup.PublishEncryptedWithDigest(t.Context(), stage, archive, backup.DefaultLimits(), key.Recipient().String())
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("admin-account"))
	return archive, key.String(), digest, hex.EncodeToString(sum[:])
}

func useFakeDocker(t *testing.T, bin string) {
	t.Helper()
	previous := findDocker
	findDocker = func() (string, error) { return bin, nil }
	t.Cleanup(func() { findDocker = previous })
}

func TestRunBootsTheRestoredBundle(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("boot refuses root")
	}
	archive, identity, digest, account := encryptedBundle(t)
	bin, _ := fakeDocker(t, "ok")
	useFakeDocker(t, bin)
	f, err := os.Open(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	report, err := Run(context.Background(), f, identity, digest, account)
	if err != nil || !report.SetupComplete || report.ArchiveSHA256 != digest {
		t.Fatalf("boot %+v %v", report, err)
	}
	if _, err := f.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(context.Background(), f, identity, strings.Repeat("0", 64), account); err == nil {
		t.Fatal("boot accepted a bundle with another digest")
	}
}

func TestRehearseSQLiteUpdateWithFakeDocker(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("rehearsal refuses root")
	}
	archive, identity, digest, account := encryptedBundle(t)
	bin, log := fakeDocker(t, "ok")
	useFakeDocker(t, bin)
	f, err := os.Open(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	scope := SQLiteUpdateScope{
		SourceImage: previousImage, TargetImage: Image,
		SourceImageID: "sha256:" + strings.Repeat("a", 64), TargetImageID: "sha256:" + strings.Repeat("b", 64),
	}
	result, err := RehearseSQLiteUpdate(context.Background(), f, identity, digest, account, scope)
	if err != nil || !result.SourceBoot || !result.TargetBoot || !result.RollbackBoot || result.CanApply {
		t.Fatalf("rehearsal %+v %v", result, err)
	}
	calls, _ := os.ReadFile(log)
	if strings.Count("\n"+string(calls), "\ncreate ") != 3 {
		t.Fatalf("expected three isolated boots:\n%s", calls)
	}
	for name, bad := range map[string]SQLiteUpdateScope{
		"same ids":     {SourceImage: previousImage, TargetImage: Image, SourceImageID: scope.SourceImageID, TargetImageID: scope.SourceImageID},
		"wrong source": {SourceImage: Image, TargetImage: Image, SourceImageID: scope.SourceImageID, TargetImageID: scope.TargetImageID},
		"bad id":       {SourceImage: previousImage, TargetImage: Image, SourceImageID: "latest", TargetImageID: scope.TargetImageID},
	} {
		if _, err := RehearseSQLiteUpdate(context.Background(), f, identity, digest, account, bad); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, err := RehearseSQLiteUpdate(context.Background(), f, identity, "bad", account, scope); err == nil {
		t.Error("bad archive digest accepted")
	}
}
