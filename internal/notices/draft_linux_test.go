package notices

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func newDraftFixture(t *testing.T) (string, *NotificationDrafts) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "state.sqlite")
	store, err := OpenNotificationDrafts(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	return path, store
}

func draftFixture() DraftInput {
	return DraftInput{
		Endpoint: "https://receiver.example/synthetic-tokenized-path",
		PinnedIP: "1.1.1.1", Preset: "slack", SigningSecret: "synthetic-signing-material",
	}
}

func TestNotificationDraftEncryptedPersistence(t *testing.T) {
	path, first := newDraftFixture(t)
	if meta, err := first.Metadata(); meta != nil || err != nil {
		t.Fatalf("expected no initial draft: %v", err)
	}
	if _, err := os.Stat(path + ".notification-draft.key"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("GET created a key: %v", err)
	}
	input := draftFixture()
	saved, err := first.Save(input)
	want := DraftMetadata{Revision: 1, AddressFamily: "ipv4", Preset: "slack", Signed: true}
	if err != nil || saved != want {
		t.Fatalf("unexpected saved metadata: %+v %v", saved, err)
	}
	for _, suffix := range []string{".key", ".bin", ".lock"} {
		fp := path + ".notification-draft" + suffix
		info, err := os.Lstat(fp)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
			t.Fatalf("%s is not private: %v", suffix, err)
		}
		data, err := os.ReadFile(fp)
		if err != nil {
			t.Fatal(err)
		}
		for _, forbidden := range []string{input.Endpoint, input.PinnedIP, input.SigningSecret} {
			if bytes.Contains(data, []byte(forbidden)) {
				t.Fatalf("%s contained plaintext", suffix)
			}
		}
	}
	reopened, err := OpenNotificationDrafts(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := reopened.Close(); err != nil {
			t.Error(err)
		}
	}()
	if meta, err := reopened.Metadata(); meta == nil || *meta != want || err != nil {
		t.Fatalf("restart could not read metadata: %v", err)
	}
	if _, err := reopened.Save(input); !errors.Is(err, ErrStaleDraft) {
		t.Fatalf("stale writer accepted: %v", err)
	}
	input.Revision = 1
	input.Preset = "ntfy"
	if updated, err := reopened.Save(input); updated.Revision != 2 || updated.Preset != "ntfy" || err != nil {
		t.Fatalf("current writer was not saved: %+v %v", updated, err)
	}
}

func TestNotificationDraftLockAndMissingKey(t *testing.T) {
	path, first := newDraftFixture(t)
	second, err := OpenNotificationDrafts(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := second.Close(); err != nil {
			t.Error(err)
		}
	}()
	lock, err := lockDraftWriter(first.root, first.stem+".lock")
	if err != nil {
		t.Fatal(err)
	}
	_, blocked := second.Save(draftFixture())
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(blocked, ErrDraftBusy) {
		t.Fatalf("independent lock holder not respected: %v", blocked)
	}
	input := draftFixture()
	if _, err := first.Save(input); err != nil {
		t.Fatal(err)
	}
	keyPath := path + ".notification-draft.key"
	blob := path + ".notification-draft.bin"
	before, err := os.ReadFile(blob)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(keyPath); err != nil {
		t.Fatal(err)
	}
	if got, err := second.Metadata(); got != nil || err == nil {
		t.Fatal("missing key did not fail closed")
	}
	input.Revision = 1
	if _, err := second.Save(input); err == nil {
		t.Fatal("allowed a write with a missing key")
	}
	after, err := os.ReadFile(blob)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("lost key allowed ciphertext replacement")
	}
	if _, err := os.Stat(keyPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("lost key was silently replaced")
	}
}

func TestNotificationDraftRejectsUnsafePathsAndFiles(t *testing.T) {
	path, store := newDraftFixture(t)
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(filepath.Dir(path), alias); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenNotificationDrafts(filepath.Join(alias, "state.sqlite")); err == nil {
		t.Fatal("symlinked state directory accepted")
	}
	input := draftFixture()
	if _, err := store.Save(input); err != nil {
		t.Fatal(err)
	}
	key := path + ".notification-draft.key"
	if err := os.Chmod(key, 0640); err != nil {
		t.Fatal(err)
	}
	if meta, err := store.Metadata(); meta != nil || err == nil {
		t.Fatal("permissive key mode accepted")
	}
	if err := os.Chmod(key, 0600); err != nil {
		t.Fatal(err)
	}
	blob := path + ".notification-draft.bin"
	data, err := os.ReadFile(blob)
	if err != nil {
		t.Fatal(err)
	}
	data[len(data)-1] ^= 1
	if err := os.WriteFile(blob, data, 0600); err != nil {
		t.Fatal(err)
	}
	if meta, err := store.Metadata(); meta != nil || err == nil {
		t.Fatal("unauthenticated ciphertext accepted")
	}
}
