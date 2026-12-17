package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filippo.io/age"
)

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
	if err := run("archive", "restore", "--archive", archive, "--identity-file", wrongFile, "--destination", target); err == nil ||
		strings.Contains(err.Error(), wrong.String()) || stdout.Len() != 0 {
		t.Fatal("failed restore was reported as successful or exposed credentials")
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("failed restore created its final destination")
	}
	if err := run("archive", "restore", "--archive", archive, "--identity-file", identityFile, "--destination", target); err != nil {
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
