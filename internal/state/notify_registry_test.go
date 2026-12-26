package state

import (
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// N02: the 19 events the worker sends are one registry. Every one is
// queued, delivered once, reported by the delivery status with its time,
// and caught up from the audit history when its queue row is missing.
func TestEveryNotifyActionIsQueuedReportedAndCaughtUp(t *testing.T) {
	actions := NotifyActions()
	if len(actions) != 19 || !slices.IsSorted(actions) {
		t.Fatalf("registry %v", actions)
	}
	for _, action := range actions {
		if !ValidAuditAction(action) {
			t.Fatalf("%s is not an audit action", action)
		}
	}
	for _, quiet := range []string{"pangolin_upgrade_started", "settings_updated", "backup_exported"} {
		if slices.Contains(actions, quiet) {
			t.Fatalf("%s is notified", quiet)
		}
	}
	s := openTestStore(t, filepath.Join(t.TempDir(), "private", "state.sqlite"))
	ctx := t.Context()
	const receiver = "receiver-under-test"
	if err := s.EnrollWebhook(ctx, receiver); err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 12, 26, 8, 0, 0, 0, time.UTC)
	deliver := func(want string) {
		t.Helper()
		batch, err := s.TakeWebhookBatch(ctx, receiver, base.Add(time.Hour).Unix(), 10)
		if err != nil || len(batch) != 1 || batch[0].Entry.Action != want {
			t.Fatalf("%s: batch %+v %v", want, batch, err)
		}
		if err := s.ConfirmWebhookOutbox(ctx, receiver, batch[0].ID); err != nil {
			t.Fatal(err)
		}
		status, err := s.ReadWebhookStatus(ctx, receiver)
		if err != nil || status.Outcome != "delivered" || status.Event != want || status.EventAt == "" || status.Pending != 0 {
			t.Fatalf("%s: status %+v %v", want, status, err)
		}
		again, err := s.TakeWebhookBatch(ctx, receiver, base.Add(2*time.Hour).Unix(), 10)
		if err != nil || len(again) != 0 {
			t.Fatalf("%s sent twice: %+v %v", want, again, err)
		}
		if legacy, err := s.TakeWebhookNotice(ctx, receiver); err != nil || legacy != nil {
			t.Fatalf("%s sent again by the legacy path: %+v %v", want, legacy, err)
		}
	}
	for i, action := range actions {
		if err := s.RecordAudit(ctx, action, "", base.Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		deliver(action)
	}
	// Catch-up: events whose queue row is missing (an older controller, or
	// a receiver enrolled mid-write) are found from the audit history.
	for i, action := range actions {
		if err := s.RecordAudit(ctx, action, "", base.Add(time.Minute+time.Duration(i)*time.Second)); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.ExecContext(ctx, "DELETE FROM webhook_outbox WHERE status = 'pending'"); err != nil {
			t.Fatal(err)
		}
		deliver(action)
	}
}
