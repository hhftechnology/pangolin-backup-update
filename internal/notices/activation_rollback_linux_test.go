//go:build linux

package notices

import (
	"errors"
	"os"
	"testing"
)

// A first activation that cannot enroll its receiver leaves nothing active.
func TestFirstActivationFailureLeavesNothingActive(t *testing.T) {
	path, drafts := newDraftFixture(t)
	db := &activationStore{fail: true}
	if _, err := drafts.Activate(t.Context(), db, 0); !errors.Is(err, ErrInvalidDraft) {
		t.Fatalf("activated revision zero: %v", err)
	}
	if _, err := drafts.Save(draftFixture()); err != nil {
		t.Fatal(err)
	}
	if _, err := drafts.Activate(t.Context(), db, 1); err == nil {
		t.Fatal("failed enrollment reported success")
	}
	if _, err := os.Stat(path + ".notification-draft.active"); !os.IsNotExist(err) {
		t.Fatalf("left an active snapshot behind: %v", err)
	}
	if _, configured, err := drafts.ActiveRevision(); err != nil || configured {
		t.Fatalf("receiver looks configured after a failed first activation: %t %v", configured, err)
	}
	if err := os.WriteFile(path+".notification-draft.active", []byte("garbage"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := drafts.Activate(t.Context(), &activationStore{}, 1); err == nil {
		t.Fatal("activated over an unreadable snapshot")
	}
}
