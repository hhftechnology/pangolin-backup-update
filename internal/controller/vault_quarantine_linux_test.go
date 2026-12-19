//go:build linux

package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func vaultWithArchive(t *testing.T, body string) (vault, digest string) {
	t.Helper()
	vault = filepath.Join(t.TempDir(), "vault")
	if err := os.Mkdir(vault, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vault, "a.age"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(body))
	return vault, hex.EncodeToString(sum[:])
}

func wantVaultError(t *testing.T, err error, part string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), part) {
		t.Fatalf("error %v, want it to mention %q", err, part)
	}
}

func TestVaultQuarantineRoundTrip(t *testing.T) {
	ctx := context.Background()
	vault, digest := vaultWithArchive(t, "ciphertext")
	if err := moveVaultArchiveWithLimit(ctx, vault, "a.age", digest, false, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(vault, quarantineDir, "a.age")); err != nil {
		t.Fatal("archive not in quarantine", err)
	}
	if err := moveVaultArchiveWithLimit(ctx, vault, "a.age", digest, true, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(vault, "a.age")); err != nil {
		t.Fatal("archive not restored", err)
	}
	if err := moveVaultArchiveWithLimit(ctx, vault, "a.age", digest, false, 0); err != nil {
		t.Fatal(err)
	}
	if err := deleteQuarantinedVaultArchive(ctx, vault, "a.age", digest, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(vault, quarantineDir, "a.age")); !os.IsNotExist(err) {
		t.Fatal("quarantined archive not deleted", err)
	}
}

func TestVaultQuarantineRefusesUnsafeState(t *testing.T) {
	ctx := context.Background()
	t.Run("vault not canonical", func(t *testing.T) {
		vault, digest := vaultWithArchive(t, "x")
		link := vault + "-link"
		if err := os.Symlink(vault, link); err != nil {
			t.Fatal(err)
		}
		wantVaultError(t, moveVaultArchiveWithLimit(ctx, link, "a.age", digest, false, 0), "canonical")
		wantVaultError(t, deleteQuarantinedVaultArchive(ctx, link, "a.age", digest, 0), "canonical")
	})
	t.Run("restore without quarantine", func(t *testing.T) {
		vault, digest := vaultWithArchive(t, "x")
		wantVaultError(t, moveVaultArchiveWithLimit(ctx, vault, "a.age", digest, true, 0), "open private quarantine")
		wantVaultError(t, deleteQuarantinedVaultArchive(ctx, vault, "a.age", digest, 0), "outside quarantine")
	})
	t.Run("quarantine is a file", func(t *testing.T) {
		vault, digest := vaultWithArchive(t, "x")
		if err := os.WriteFile(filepath.Join(vault, quarantineDir), nil, 0600); err != nil {
			t.Fatal(err)
		}
		wantVaultError(t, moveVaultArchiveWithLimit(ctx, vault, "a.age", digest, false, 0), "open private quarantine")
	})
	t.Run("quarantine is shared", func(t *testing.T) {
		vault, digest := vaultWithArchive(t, "x")
		if err := os.Mkdir(filepath.Join(vault, quarantineDir), 0755); err != nil {
			t.Fatal(err)
		}
		wantVaultError(t, moveVaultArchiveWithLimit(ctx, vault, "a.age", digest, false, 0), "open private quarantine")
	})
	t.Run("archive missing", func(t *testing.T) {
		vault, digest := vaultWithArchive(t, "x")
		wantVaultError(t, moveVaultArchiveWithLimit(ctx, vault, "b.age", digest, false, 0), "final check")
	})
	t.Run("archive readable by others", func(t *testing.T) {
		vault, digest := vaultWithArchive(t, "x")
		if err := os.Chmod(filepath.Join(vault, "a.age"), 0644); err != nil {
			t.Fatal(err)
		}
		wantVaultError(t, moveVaultArchiveWithLimit(ctx, vault, "a.age", digest, false, 0), "bounded private regular file")
	})
	t.Run("archive too large", func(t *testing.T) {
		vault, digest := vaultWithArchive(t, "0123456789")
		wantVaultError(t, moveVaultArchiveWithLimit(ctx, vault, "a.age", digest, false, 4), "bounded private regular file")
	})
	t.Run("archive hard linked", func(t *testing.T) {
		vault, digest := vaultWithArchive(t, "x")
		if err := os.Link(filepath.Join(vault, "a.age"), filepath.Join(vault, "b.age")); err != nil {
			t.Fatal(err)
		}
		wantVaultError(t, moveVaultArchiveWithLimit(ctx, vault, "a.age", digest, false, 0), "bounded private regular file")
	})
	t.Run("fingerprint mismatch", func(t *testing.T) {
		vault, _ := vaultWithArchive(t, "x")
		wantVaultError(t, moveVaultArchiveWithLimit(ctx, vault, "a.age", strings.Repeat("0", 64), false, 0), "fingerprint")
	})
	t.Run("cancelled", func(t *testing.T) {
		vault, digest := vaultWithArchive(t, "x")
		cancelled, cancel := context.WithCancel(ctx)
		cancel()
		if err := moveVaultArchiveWithLimit(cancelled, vault, "a.age", digest, false, 0); err == nil {
			t.Fatal("cancelled move succeeded")
		}
	})
	t.Run("name already quarantined", func(t *testing.T) {
		vault, digest := vaultWithArchive(t, "x")
		if err := os.Mkdir(filepath.Join(vault, quarantineDir), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(vault, quarantineDir, "a.age"), []byte("old"), 0600); err != nil {
			t.Fatal(err)
		}
		wantVaultError(t, moveVaultArchiveWithLimit(ctx, vault, "a.age", digest, false, 0), "without overwriting")
		// The vault copy also exists, so deleting the quarantined one is refused.
		wantVaultError(t, deleteQuarantinedVaultArchive(ctx, vault, "a.age", digest, 0), "outside quarantine")
	})
}

func TestDeleteQuarantinedVaultArchiveChecksTheFile(t *testing.T) {
	ctx := context.Background()
	quarantined := func(t *testing.T, body string, mode os.FileMode) (string, string) {
		t.Helper()
		vault, digest := vaultWithArchive(t, body)
		if err := moveVaultArchiveWithLimit(ctx, vault, "a.age", digest, false, 0); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(filepath.Join(vault, quarantineDir, "a.age"), mode); err != nil {
			t.Fatal(err)
		}
		return vault, digest
	}
	vault, digest := quarantined(t, "x", 0600)
	wantVaultError(t, deleteQuarantinedVaultArchive(ctx, vault, "b.age", digest, 0), "final verification")
	wantVaultError(t, deleteQuarantinedVaultArchive(ctx, vault, "a.age", strings.Repeat("0", 64), 0), "fingerprint")
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := deleteQuarantinedVaultArchive(cancelled, vault, "a.age", digest, 0); err == nil {
		t.Fatal("cancelled delete succeeded")
	}
	vault, digest = quarantined(t, "x", 0644)
	wantVaultError(t, deleteQuarantinedVaultArchive(ctx, vault, "a.age", digest, 0), "bounded private regular file")
	vault, digest = quarantined(t, "0123456789", 0600)
	wantVaultError(t, deleteQuarantinedVaultArchive(ctx, vault, "a.age", digest, 4), "bounded private regular file")
	if err := os.Chmod(filepath.Join(vault, quarantineDir), 0755); err != nil {
		t.Fatal(err)
	}
	wantVaultError(t, deleteQuarantinedVaultArchive(ctx, vault, "a.age", digest, 0), "open private quarantine")
	if err := os.Chmod(vault, 0755); err != nil {
		t.Fatal(err)
	}
	wantVaultError(t, deleteQuarantinedVaultArchive(ctx, vault, "a.age", digest, 0), "canonical")
}
