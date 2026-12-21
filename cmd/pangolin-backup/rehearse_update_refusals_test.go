package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filippo.io/age"

	"github.com/hhftechnology/pangolin-backup-update/internal/rescueboot"
)

func TestSQLiteRehearsalRefusesMissingInputsAndKeepsTheResult(t *testing.T) {
	dir := t.TempDir()
	write := func(name, data string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	archive := "fixture ciphertext"
	id, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	key := write("identity", id.String())
	manifest := write("manifest", `{"containers":["pangolin"]}`)
	archivePath := write("backup.age", archive)
	scope := rescueboot.SQLiteUpdateScope{Container: "pangolin", ContainerID: strings.Repeat("b", 64), SourceImageID: "source", TargetImageID: "target"}
	observe := func(context.Context, []byte) (rescueboot.SQLiteUpdateScope, error) { return scope, nil }
	launched := false
	runner := func(context.Context, io.ReadSeeker, string, string, string, rescueboot.SQLiteUpdateScope) (rescueboot.Rehearsal, error) {
		launched = true
		return rescueboot.Rehearsal{SourceBoot: true}, nil
	}
	base := func(review string) []string {
		return []string{"--isolated-local-docker", "--source-version", "1.28.2", "--target-version", "1.28.3",
			"--manifest", manifest, "--review-dir", review, "--archive", archivePath,
			"--expected-sha256", reviewDigest([]byte(archive)), "--account-sha256", strings.Repeat("a", 64)}
	}
	with := func(list []string, flag, value string) []string {
		out := append([]string(nil), list...)
		for i := range out {
			if out[i] == flag {
				out[i+1] = value
			}
		}
		return out
	}
	review := filepath.Join(dir, "review")
	preview := append(base(review), "--preview")
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for name, err := range map[string]error{
		"missing manifest": rehearseSQLiteUpdate(t.Context(), with(preview, "--manifest", filepath.Join(dir, "none")), io.Discard, observe, runner),
		"missing archive":  rehearseSQLiteUpdate(t.Context(), with(preview, "--archive", filepath.Join(dir, "none")), io.Discard, observe, runner),
		"observe failed": rehearseSQLiteUpdate(t.Context(), preview, io.Discard, func(context.Context, []byte) (rescueboot.SQLiteUpdateScope, error) {
			return scope, errors.New("docker unavailable")
		}, runner),
		"canceled":            rehearseSQLiteUpdate(canceled, preview, io.Discard, observe, runner),
		"existing review dir": rehearseSQLiteUpdate(t.Context(), with(preview, "--review-dir", dir), io.Discard, observe, runner),
		"approve in missing dir": rehearseSQLiteUpdate(t.Context(), append(base(filepath.Join(dir, "none")), "--approve", strings.Repeat("c", 64), "--identity-file", key),
			io.Discard, observe, runner),
	} {
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	var out strings.Builder
	if err := rehearseSQLiteUpdate(t.Context(), preview, &out, observe, runner); err != nil {
		t.Fatal(err)
	}
	digest := reviewDigest([]byte(strings.TrimSpace(mustReadFile(t, filepath.Join(review, "review.json")))))
	approve := append(base(review), "--approve", digest, "--identity-file", filepath.Join(dir, "no-identity"))
	if err := rehearseSQLiteUpdate(t.Context(), approve, io.Discard, observe, runner); err == nil || launched {
		t.Fatalf("ran without a readable identity: %v", err)
	}
	// A result that cannot be recorded is reported, never silently lost.
	if err := os.WriteFile(filepath.Join(review, "result.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	approve = with(approve, "--identity-file", key)
	if err := rehearseSQLiteUpdate(t.Context(), approve, io.Discard, observe, runner); err == nil || !strings.Contains(err.Error(), "durable rehearsal result") || !launched {
		t.Fatalf("lost result accepted: %v", err)
	}
}

func mustReadFile(t *testing.T, path string) string {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}
