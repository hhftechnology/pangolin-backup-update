package rescuestage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMailboxRoundTripCancelCleanupAndHeartbeat(t *testing.T) {
	t.Parallel()
	mailbox := filepath.Join(t.TempDir(), "mailbox")
	if err := os.Mkdir(mailbox, 0700); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	if err := WriteHeartbeat(mailbox, "with-crowdsec", now); err != nil {
		t.Fatal(err)
	}
	hb, fresh, err := ReadHeartbeat(mailbox, now.Add(10*time.Second), 30*time.Second)
	if err != nil || !fresh || hb == nil || hb.Profile != "with-crowdsec" {
		t.Fatalf("ReadHeartbeat = (%+v, %t, %v)", hb, fresh, err)
	}
	_, stale, err := ReadHeartbeat(mailbox, now.Add(2*time.Minute), 30*time.Second)
	if err != nil || stale {
		t.Fatalf("expected stale heartbeat, got fresh=%t err=%v", stale, err)
	}

	// Unclaimed cancellation must remove the ticket directory (R-6).
	cancelCtx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	req := Request{
		Action:           Preview,
		Profile:          "with-crowdsec",
		JobID:            "job-alpha",
		BackupID:         "backup-01",
		CiphertextSHA256: strings.Repeat("a", 64),
	}
	if _, err := Call(cancelCtx, mailbox, req); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("expected ErrUnavailable on worker timeout, got %v", err)
	}
	entries, err := Entries(mailbox)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if Ticket(entry) {
			t.Fatalf("unclaimed ticket leaked after cancellation: %s", entry.Name())
		}
	}

	// Stale .tmp cleanup (R-7).
	if err := os.WriteFile(filepath.Join(mailbox, "orphan.tmp"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if removed := CleanStaleTickets(mailbox, now, time.Minute); removed != 1 {
		t.Fatalf("CleanStaleTickets removed %d, want 1", removed)
	}

	// Typed HoldReason propagation (M-10).
	done := make(chan struct{})
	go func() {
		defer close(done)
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			items, _ := Entries(mailbox)
			for _, item := range items {
				if Ticket(item) {
					dir := filepath.Join(mailbox, item.Name())
					if _, err := Take(dir); err == nil {
						_ = Respond(dir, Response{Held: true, Reason: "digest_mismatch"})
						return
					}
				}
			}
			time.Sleep(15 * time.Millisecond)
		}
	}()
	callCtx, callCancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer callCancel()
	_, callErr := Call(callCtx, mailbox, req)
	<-done
	if !errors.Is(callErr, ErrHeld) || HoldReasonFromError(callErr) != "digest_mismatch" {
		t.Fatalf("expected HeldError(digest_mismatch), got %v (reason=%q)", callErr, HoldReasonFromError(callErr))
	}
}
