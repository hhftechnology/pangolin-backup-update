package notices

import (
	"bytes"
	"context"
	"errors"
	"os"
	"testing"
)

type activationStore struct {
	Store
	receiver string
	fail     bool
}

func (s *activationStore) EnrollWebhook(_ context.Context, receiver string) error {
	if s.fail {
		return errors.New("enrollment unavailable")
	}
	s.receiver = receiver
	return nil
}

func TestActivationSnapshot(t *testing.T) {
	path, drafts := newDraftFixture(t)
	db := new(activationStore)
	ctx := t.Context()
	fallback := Options{Endpoint: "https://fallback.example/event", Address: "8.8.8.8"}
	input := draftFixture()
	if _, err := drafts.Save(input); err != nil {
		t.Fatal(err)
	}
	if hook, rev, err := drafts.Restore(ctx, db, fallback); err != nil || hook == nil || hook.endpoint != fallback.Endpoint || rev != 0 {
		t.Fatalf("environment fallback: %v", err)
	}
	if _, err := drafts.Activate(ctx, db, 2); !errors.Is(err, ErrStaleDraft) {
		t.Fatal("accepted stale activation")
	}
	hook, err := drafts.Activate(ctx, db, 1)
	if err != nil || hook == nil || db.receiver != hook.receiver || hook.endpoint != input.Endpoint || hook.preset != input.Preset || string(hook.secret) != input.SigningSecret {
		t.Fatalf("activation failed: %v", err)
	}
	file := path + ".notification-draft.active"
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{input.Endpoint, input.PinnedIP, input.SigningSecret} {
		if bytes.Contains(data, []byte(secret)) {
			t.Fatal("snapshot leaked plaintext")
		}
	}
	next := input
	next.Revision = 1
	next.PinnedIP = "8.8.8.8"
	next.SigningSecret = "new-signing-material"
	if _, err := drafts.Save(next); err != nil {
		t.Fatal(err)
	}
	db.fail = true
	if _, err := drafts.Activate(ctx, db, 2); err == nil {
		t.Fatal("failed enrollment reported success")
	}
	db.fail = false
	restarted, err := OpenNotificationDrafts(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = restarted.Close() }()
	restored, rev, err := restarted.Restore(ctx, db, fallback)
	if err != nil || rev != 1 || restored == nil || restored.receiver != hook.receiver || string(restored.secret) != input.SigningSecret {
		t.Fatalf("active revision changed after editing draft: %v", err)
	}
	if _, err := restarted.Activate(ctx, db, 1); !errors.Is(err, ErrStaleDraft) {
		t.Fatal("accepted replaced draft")
	}
	if newHook, err := restarted.Activate(ctx, db, 2); err != nil || newHook == nil || newHook.receiver == hook.receiver {
		t.Fatalf("new pin did not change receiver: %v", err)
	}
	if err := restarted.Disable(ctx, db); err != nil || db.receiver != "" {
		t.Fatalf("disable failed: %v", err)
	}
	if rev, configured, err := drafts.ActiveRevision(); err != nil || !configured || rev != 0 {
		t.Fatalf("disabled state unreadable: %v", err)
	}
	if hook, _, err := drafts.Restore(ctx, db, fallback); err != nil || hook != nil {
		t.Fatalf("environment resumed after disable: %v", err)
	}
	draft, err := os.ReadFile(path + ".notification-draft.bin")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, draft, 0600); err != nil {
		t.Fatal(err)
	}
	if hook, _, err := drafts.Restore(ctx, db, fallback); err == nil || hook != nil {
		t.Fatal("draft accepted as active snapshot")
	}
}

func TestDisableBeforeFirstDraft(t *testing.T) {
	_, drafts := newDraftFixture(t)
	db := new(activationStore)
	if err := drafts.Disable(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if _, err := drafts.Save(draftFixture()); err != nil {
		t.Fatal(err)
	}
	if rev, configured, err := drafts.ActiveRevision(); err != nil || !configured || rev != 0 {
		t.Fatalf("draft changed disabled state: %v", err)
	}
}
