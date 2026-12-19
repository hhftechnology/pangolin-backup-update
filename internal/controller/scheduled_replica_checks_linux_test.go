//go:build linux

package controller

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func privateDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestScheduledReplicaRefusesUnsafeCopies(t *testing.T) {
	src, dst := privateDir(t), privateDir(t)
	marker := strings.Repeat("b", 64)
	const id = "scheduled-pangolin-20261219"
	content := []byte("scheduled ciphertext")
	sum := sha256.Sum256(content)
	digest := hex.EncodeToString(sum[:])
	if err := os.WriteFile(filepath.Join(src, id+".age"), content, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dst, replicaMarker), []byte(marker+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	shared := t.TempDir()
	if err := os.Chmod(shared, 0777); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		replica         *scheduledReplica
		vault, id, hash string
	}{
		"manual archive id":   {&scheduledReplica{dir: dst, marker: marker}, src, "manual", digest},
		"short digest":        {&scheduledReplica{dir: dst, marker: marker}, src, id, "abc"},
		"same directory":      {&scheduledReplica{dir: src, marker: marker}, src, id, digest},
		"missing secondary":   {&scheduledReplica{dir: filepath.Join(dst, "absent"), marker: marker}, src, id, digest},
		"shared secondary":    {&scheduledReplica{dir: shared, marker: marker}, src, id, digest},
		"overlapping input":   {&scheduledReplica{dir: dst, marker: marker, excludedDirs: []string{dst}}, src, id, digest},
		"missing input":       {&scheduledReplica{dir: dst, marker: marker, excludedDirs: []string{filepath.Join(src, "gone")}}, src, id, digest},
		"oversized archive":   {&scheduledReplica{dir: dst, marker: marker, archiveMaxBytes: 4}, src, id, digest},
		"missing primary":     {&scheduledReplica{dir: dst, marker: marker}, src, "scheduled-pangolin-20261218", digest},
		"wrong primary bytes": {&scheduledReplica{dir: dst, marker: marker}, src, id, strings.Repeat("e", 64)},
	} {
		if err := c.replica.copy(t.Context(), c.vault, c.id, c.hash); err == nil {
			t.Errorf("%s: copied to the secondary vault", name)
		}
	}
	entries, err := os.ReadDir(dst)
	if err != nil || len(entries) != 1 {
		t.Fatalf("a refused copy left files behind: %v %v", entries, err)
	}
}

func TestScheduledReplicaEnrollment(t *testing.T) {
	marker := strings.Repeat("b", 64)
	for name, options := range map[string]BackupScheduleOptions{
		"relative directory": {Time: "02:15", Timezone: "UTC", ReplicaDirectory: "replica", ReplicaMarker: marker},
		"uppercase marker":   {Time: "02:15", Timezone: "UTC", ReplicaDirectory: "/srv/replica", ReplicaMarker: strings.ToUpper(marker)},
		"marker alone":       {Time: "02:15", Timezone: "UTC", ReplicaMarker: marker},
	} {
		if _, err := NewBackupSchedule(options); err == nil {
			t.Errorf("%s: accepted a bad secondary vault enrollment", name)
		}
	}

	opts, db, settings := stageArchiveBase(t)
	opts.RetentionScopeID = "replica-scope"
	archive, err := configureStageArchive(settings, db, opts)
	if err != nil {
		t.Fatal(err)
	}
	inside, err := NewBackupSchedule(BackupScheduleOptions{Time: "02:15", Timezone: "UTC", ReplicaDirectory: filepath.Join(opts.VaultDirectory, "replica"), ReplicaMarker: marker})
	if err != nil {
		t.Fatal(err)
	}
	if err := inside.configure(archive); err == nil || !strings.Contains(err.Error(), "separate") {
		t.Fatalf("accepted a secondary vault inside the primary vault: %v", err)
	}
	separate, err := NewBackupSchedule(BackupScheduleOptions{Time: "02:15", Timezone: "UTC", ReplicaDirectory: privateDir(t), ReplicaMarker: marker})
	if err != nil {
		t.Fatal(err)
	}
	if err := separate.configure(archive); err != nil || separate.replica.enrollment == "" || len(separate.replica.excludedDirs) != 4 {
		t.Fatalf("separate secondary vault was not enrolled: %v %+v", err, separate.replica)
	}

	unscoped, _, unscopedSettings := stageArchiveBase(t)
	plain, err := configureStageArchive(unscopedSettings, db, unscoped)
	if err != nil {
		t.Fatal(err)
	}
	needsScope, err := NewBackupSchedule(BackupScheduleOptions{Time: "02:15", Timezone: "UTC", ReplicaDirectory: privateDir(t), ReplicaMarker: marker})
	if err != nil {
		t.Fatal(err)
	}
	if err := needsScope.configure(plain); err == nil || !strings.Contains(err.Error(), "scoped") {
		t.Fatalf("accepted a secondary vault without scoped archive state: %v", err)
	}
}
