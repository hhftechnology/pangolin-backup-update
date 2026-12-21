package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"filippo.io/age"

	"github.com/hhftechnology/pangolin-backup-update/internal/rescueboot"
)

func TestSQLiteRehearsalRequiresExplicitEngineAndSupportedVersionPair(t *testing.T) {
	digest := strings.Repeat("a", 64)
	required := []string{"--archive", "archive.age", "--identity-file", "recovery.identity",
		"--expected-sha256", digest, "--account-sha256", digest}
	for _, flags := range [][]string{
		{"--source-version", "1.28.2", "--target-version", "1.28.3"},
		{"--isolated-local-docker", "--source-version", "1.28.1", "--target-version", "1.28.3"},
		{"--isolated-local-docker", "--source-version", "1.28.3", "--target-version", "1.28.2"},
		{"--isolated-local-docker", "--source-version", "1.28.2", "--target-version", "latest"},
	} {
		var out bytes.Buffer
		err := rehearseSQLiteUpdate(t.Context(), append(flags, required...), &out, nil,
			func(context.Context, io.ReadSeeker, string, string, string, rescueboot.SQLiteUpdateScope) (rescueboot.Rehearsal, error) {
				t.Fatal("invoked Docker rehearsal without the supported isolated profile")
				return rescueboot.Rehearsal{}, nil
			})
		if err == nil || !strings.Contains(err.Error(), "use rehearse-sqlite-update") || out.Len() != 0 {
			t.Fatalf("unexpected result for unsupported flags: %v %s", err, &out)
		}
	}
}

func TestSQLiteReviewRequiresExactFreshEvidenceAndConsumesOnce(t *testing.T) {
	dir := t.TempDir()
	input := func(name, data string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	archive := "fixture ciphertext"
	archivePath := input("backup.age", archive)
	id, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	key := input("identity", id.String())
	account := strings.Repeat("a", 64)
	journal := filepath.Join(dir, "approval")
	args := []string{"--isolated-local-docker", "--source-version", "1.28.2", "--target-version", "1.28.3",
		"--manifest", input("manifest", `{"containers":["pangolin"]}`), "--review-dir", journal,
		"--archive", archivePath, "--expected-sha256", reviewDigest([]byte(archive)), "--account-sha256", account}
	scope := rescueboot.SQLiteUpdateScope{Container: "pangolin", ContainerID: strings.Repeat("b", 64), SourceImageID: "source", TargetImageID: "target"}
	observe := func(context.Context, []byte) (rescueboot.SQLiteUpdateScope, error) { return scope, nil }
	var launches atomic.Int32
	runner := func(_ context.Context, r io.ReadSeeker, _ string, sha, id string, got rescueboot.SQLiteUpdateScope) (rescueboot.Rehearsal, error) {
		launches.Add(1)
		body, err := io.ReadAll(r)
		if err != nil || string(body) != archive || got != scope || sha != reviewDigest(body) || id != account {
			t.Errorf("runner did not receive the approved inputs")
		}
		return rescueboot.Rehearsal{SourceBoot: true, CandidateAttempted: true, RollbackAttempted: true,
			RollbackUsedFreshSnapshot: true, RollbackBoot: true}, errors.New("private details must stay out of the journal")
	}
	var preview bytes.Buffer
	if err := rehearseSQLiteUpdate(t.Context(), append(args, "--preview"), &preview, observe, runner); err != nil {
		t.Fatal(err)
	}
	var review sqliteReviewOutput
	if err := json.Unmarshal(preview.Bytes(), &review); err != nil || !review.IsolatedOnly || review.CanApply || !validReviewDigest(review.ReviewSHA256) {
		t.Fatalf("unexpected preview: %v", err)
	}
	apply := func(digest string) error {
		params := append(append([]string(nil), args...), "--approve", digest, "--identity-file", key)
		return rehearseSQLiteUpdate(t.Context(), params, io.Discard, observe, runner)
	}
	if err := apply(strings.Repeat("c", 64)); err == nil {
		t.Fatal("accepted wrong approval")
	}
	original := scope
	for _, changed := range []rescueboot.SQLiteUpdateScope{
		{Container: original.Container, ContainerID: strings.Repeat("d", 64), SourceImageID: original.SourceImageID, TargetImageID: original.TargetImageID},
		{Container: original.Container, ContainerID: original.ContainerID, SourceImageID: original.SourceImageID, TargetImageID: "changed"},
	} {
		scope = changed
		if err := apply(review.ReviewSHA256); err == nil {
			t.Fatal("accepted changed observation")
		}
	}
	scope = original
	if f := input("backup.age", "modified archive"); f != archivePath {
		t.Fatal("unexpected archive path")
	}
	if err := apply(review.ReviewSHA256); err == nil || launches.Load() != 0 {
		t.Fatal("tampered archive reached the runner")
	}
	input("backup.age", archive)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if err := apply(review.ReviewSHA256); err == nil {
				t.Error("failed runner or replay reported success")
			}
		})
	}
	wg.Wait()
	if launches.Load() != 1 {
		t.Fatalf("expected one launch even with a failed runner, got %d", launches.Load())
	}
	resultPath := filepath.Join(journal, "result.json")
	body, err := os.ReadFile(resultPath)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(resultPath)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("result must be private: %v", err)
	}
	var result sqliteRehearsalResult
	if err := json.Unmarshal(body, &result); err != nil || result.ReviewSHA256 != review.ReviewSHA256 ||
		result.ArchiveSHA256 != review.ArchiveSHA256 || result.StartedAt.IsZero() ||
		result.FinishedAt.Before(result.StartedAt) || result.Outcome != "failed" ||
		!result.SourceBoot || !result.CandidateAttempted || !result.RollbackAttempted || !result.RollbackBoot || result.TargetBoot || result.CanApply ||
		bytes.Contains(body, []byte("private details")) {
		t.Fatalf("incorrect failure record: %+v (%v)", result, err)
	}

}

func TestSQLiteReviewRejectsExpiredAndSymlinkedReview(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := openReviewDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	}()
	now := time.Now().UTC()
	scope := rescueboot.SQLiteUpdateScope{}
	body, err := json.Marshal(sqliteReview{Scope: scope, ArchiveSHA256: "archive", AccountSHA256: "account", Nonce: "fixture", ExpiresAt: now})
	if err != nil {
		t.Fatal(err)
	}
	if err := writeReviewFile(root, "review.json", body); err != nil {
		t.Fatal(err)
	}
	if err := checkSQLiteApproval(root, reviewDigest(body), scope, "archive", "account", now); err == nil {
		t.Fatal("approved after expiry")
	}
	if err := checkSQLiteApproval(root, reviewDigest(body), scope, "archive", "other", now.Add(-time.Minute)); err == nil {
		t.Fatal("approved another recovery scope")
	}
	link := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(dir, link); err != nil {
		t.Skipf("cannot create test directory symlink: %v", err)
	}
	if linked, err := openReviewDir(link); err == nil {
		t.Fatal(errors.Join(errors.New("opened symlinked review directory"), linked.Close()))
	}
}
