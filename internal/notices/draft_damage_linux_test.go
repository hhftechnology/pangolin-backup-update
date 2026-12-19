//go:build linux

package notices

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A damaged, replaced or loosened draft file is reported, never decoded into
// a partial receiver configuration.
func TestNotificationDraftDetectsDamage(t *testing.T) {
	path, store := newDraftFixture(t)
	if _, err := store.Save(draftFixture()); err != nil {
		t.Fatal(err)
	}
	bin := path + ".notification-draft.bin"
	key := path + ".notification-draft.key"
	original, err := os.ReadFile(bin)
	if err != nil {
		t.Fatal(err)
	}
	restore := func() {
		t.Helper()
		if err := os.WriteFile(bin, original, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(bin, 0600); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(name, want string) {
		t.Helper()
		if _, err := store.Metadata(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", name, err, want)
		}
	}

	tampered := append([]byte(nil), original...)
	tampered[len(tampered)-1] ^= 0xff
	if err := os.WriteFile(bin, tampered, 0600); err != nil {
		t.Fatal(err)
	}
	expect("tampered ciphertext", "authentication failed")
	restore()

	if err := os.Chmod(bin, 0644); err != nil {
		t.Fatal(err)
	}
	expect("readable draft", "private and bounded")
	restore()

	keyBytes, err := os.ReadFile(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(key); err != nil {
		t.Fatal(err)
	}
	expect("missing key", "key unavailable")
	if err := os.WriteFile(key, keyBytes[:8], 0600); err != nil {
		t.Fatal(err)
	}
	expect("short key", "key unavailable")
	if err := os.WriteFile(key, keyBytes, 0600); err != nil {
		t.Fatal(err)
	}

	// A record that decrypts but is not a saved draft is refused too.
	if err := store.persist(DraftInput{Revision: 0, Endpoint: "x"}, append([]byte(nil), keyBytes...), store.stem+".bin", store.aad); err != nil {
		t.Fatal(err)
	}
	expect("unsaved record", "not a valid record")
	bad := draftFixture()
	bad.Revision, bad.PinnedIP = 3, "not-an-address"
	if err := store.persist(bad, append([]byte(nil), keyBytes...), store.stem+".bin", store.aad); err != nil {
		t.Fatal(err)
	}
	expect("invalid receiver", "not a valid record")
	if err := os.WriteFile(bin, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	expect("plaintext record", "authentication failed")
}

func TestNotificationDraftValidation(t *testing.T) {
	_, store := newDraftFixture(t)
	for name, change := range map[string]func(*DraftInput){
		"short secret":       func(d *DraftInput) { d.SigningSecret = "short" },
		"secret with spaces": func(d *DraftInput) { d.SigningSecret = "synthetic signing material" },
		"long secret":        func(d *DraftInput) { d.SigningSecret = strings.Repeat("s", 1025) },
		"negative revision":  func(d *DraftInput) { d.Revision = -1 },
		"plain HTTP":         func(d *DraftInput) { d.Endpoint = "http://receiver.example/path" },
		"private pin":        func(d *DraftInput) { d.PinnedIP = "10.0.0.1" },
	} {
		input := draftFixture()
		change(&input)
		if _, err := store.Save(input); !errors.Is(err, ErrInvalidDraft) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenNotificationDrafts(filepath.Join(dir, "state.sqlite")); err == nil {
		t.Error("opened drafts in a directory other users can read")
	}
}
