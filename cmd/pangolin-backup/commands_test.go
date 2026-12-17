package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filippo.io/age"
	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
	"github.com/hhftechnology/pangolin-backup-update/internal/upstream"
)

func TestCheckUpstreamCommand(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	for _, args := range [][]string{
		{"check-upstream"},
		{"check-upstream", "--installed", "latest"},
		{"check-upstream", "--installed", "1.28.3", "extra"},
	} {
		if err := command(t.Context(), args, &out); err == nil || out.Len() != 0 {
			t.Fatalf("invalid invocation %v wrote a report or returned success: %v", args, err)
		}
	}
	want := upstream.Report{
		Installed: "1.28.3", Latest: "1.28.4", Tag: "1.28.4",
		ReleaseURL: "https://github.com/fosrl/pangolin/releases/tag/1.28.4", Status: upstream.UpdateAvailable,
	}
	args := []string{"--installed", "v1.28.3"}
	if err := checkUpstream(t.Context(), args, &out, func(ctx context.Context, installed string) (upstream.Report, error) {
		if ctx != t.Context() || installed != "v1.28.3" {
			t.Fatal("check did not receive the supplied version and caller context")
		}
		return want, nil
	}); err != nil {
		t.Fatal(err)
	}
	var got upstream.Report
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || got != want {
		t.Fatalf("report = %#v, err = %v", got, err)
	}
	out.Reset()
	if err := checkUpstream(t.Context(), args, &out, func(context.Context, string) (upstream.Report, error) {
		return upstream.Report{}, upstream.ErrRateLimited
	}); !errors.Is(err, upstream.ErrRateLimited) || out.Len() != 0 {
		t.Fatalf("failed upstream check wrote a report or lost the error: %v", err)
	}
}

func TestEncryptedArchiveCommands(t *testing.T) {
	dir := t.TempDir()
	stage := filepath.Join(dir, "staged")
	vault := filepath.Join(dir, "vault")
	for _, p := range []string{stage, vault} {
		if err := os.Mkdir(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	identity, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	wrong, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	recipientFile, identityFile, wrongFile := filepath.Join(vault, "recipient"), filepath.Join(vault, "identity"), filepath.Join(vault, "wrong")
	write(recipientFile, identity.Recipient().String()+"\n")
	write(identityFile, "# recovery key fixture\n"+identity.String()+"\n")
	write(wrongFile, wrong.String()+"\n")
	write(filepath.Join(stage, "fixture.txt"), "pangolin backup test content")
	archive := filepath.Join(vault, "fixture.age")
	target := filepath.Join(dir, "restored")
	var stdout bytes.Buffer
	run := func(args ...string) error { stdout.Reset(); return command(context.Background(), args, &stdout) }
	if err := run("archive", "create", "--staged", stage, "--recipient-file", recipientFile, "--output", filepath.Join(stage, "recursive.age")); err == nil {
		t.Fatal("accepted archive path inside staging directory")
	}
	create := []string{"archive", "create", "--staged", stage, "--recipient-file", recipientFile, "--output", archive}
	if err := run(create...); err != nil {
		t.Fatal(err)
	}
	ciphertext, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(ciphertext, []byte("pangolin backup test content")) {
		t.Fatal("archive contains file plaintext")
	}
	if err := run(create...); err == nil {
		t.Fatal("overwrote existing archive")
	}
	current, err := os.ReadFile(archive)
	if err != nil || !bytes.Equal(ciphertext, current) {
		t.Fatal("duplicate operation changed original archive")
	}
	if err := run("archive", "verify", "--archive", archive, "--identity-file", identityFile); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(ciphertext)
	digest := hex.EncodeToString(sum[:])
	wrongDigest := strings.Repeat("0", 64)
	if err := run("archive", "verify", "--archive", archive, "--identity-file", identityFile, "--expected-sha256", digest); err != nil {
		t.Fatal(err)
	}
	if err := run("archive", "verify", "--archive", archive, "--identity-file", identityFile, "--expected-sha256", wrongDigest); !errors.Is(err, backup.ErrCiphertextDigestMismatch) {
		t.Fatalf("verified a different encrypted artifact: %v", err)
	}
	if err := run("archive", "restore", "--archive", archive, "--identity-file", identityFile, "--destination", target, "--expected-sha256", wrongDigest); !errors.Is(err, backup.ErrCiphertextDigestMismatch) ||
		stdout.Len() != 0 {
		t.Fatalf("accepted or reported a substituted archive: %v", err)
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("digest mismatch published the target")
	}
	if err := run("archive", "verify", "--archive", archive, "--identity-file", identityFile, "--expected-sha256="); err == nil {
		t.Fatal("empty supplied digest disabled verification")
	}
	tailed := filepath.Join(vault, "trailing.age")
	if err := os.WriteFile(tailed, append(bytes.Clone(ciphertext), 0), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run("archive", "restore", "--archive", tailed, "--identity-file", identityFile, "--destination", target, "--expected-sha256", digest); err == nil {
		t.Fatal("accepted a file with appended ciphertext")
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("appended ciphertext published the target")
	}
	if err := run("archive", "restore", "--archive", archive, "--identity-file", wrongFile, "--destination", target); err == nil ||
		strings.Contains(err.Error(), wrong.String()) || stdout.Len() != 0 {
		t.Fatal("failed restore was reported as successful or exposed credentials")
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("failed restore created its final destination")
	}
	if err := run("archive", "restore", "--archive", archive, "--identity-file", identityFile, "--destination", target, "--expected-sha256", digest); err != nil {
		t.Fatal(err)
	}
	payload, err := os.ReadFile(filepath.Join(target, "fixture.txt"))
	if err != nil || string(payload) != "pangolin backup test content" {
		t.Fatal("wrong restored content")
	}
	if err := run("archive", "restore", "--archive", archive, "--identity-file", identityFile, "--destination", target); err == nil {
		t.Fatal("restored over an existing directory")
	}
}

func TestPrivateCLIFileValidation(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "identity")
	if err := os.WriteFile(key, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(key, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := readAgeKey(key, true); err == nil {
		t.Fatal("accepted broadly readable key")
	}
}

func TestCanceledArchiveDoesNotStart(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := command(ctx, []string{"archive", "create"}, &bytes.Buffer{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("wanted cancellation, got %v", err)
	}
}
