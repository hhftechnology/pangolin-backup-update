package state

import (
	"path/filepath"
	"testing"
)

func TestWebhookFutureOnlyAndNeverReplaysReservedAttempt(t *testing.T) {
	statePath := filepath.Join(privateTempDir(t), "controller.sqlite")
	ctx := t.Context()
	s, err := Open(statePath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if s != nil {
			if err := s.Close(); err != nil {
				t.Error(err)
			}
		}
	}()
	add := func(action string) {
		t.Helper()
		if _, e := s.db.ExecContext(ctx, "INSERT INTO audit_history(occurred_at,action) VALUES('2026-12-17T12:00:00Z',?)", action); e != nil {
			t.Fatal(e)
		}
	}
	enroll := func(receiver string) {
		t.Helper()
		if e := s.EnrollWebhook(ctx, receiver); e != nil {
			t.Fatal(e)
		}
	}
	take := func(receiver, want string) *Entry {
		t.Helper()
		got, e := s.TakeWebhookNotice(ctx, receiver)
		if e != nil || want == "" && got != nil || want != "" && (got == nil || got.Action != want) {
			t.Fatalf("wanted %q: %+v %v", want, got, e)
		}
		return got
	}
	check := func(receiver string, want WebhookStatus) {
		t.Helper()
		got, err := s.ReadWebhookStatus(ctx, receiver)
		if err != nil || got != want {
			t.Fatalf("wanted %+v, got %+v: %v", want, got, err)
		}
	}
	add("backup_sealed")
	if _, err := s.db.ExecContext(ctx, v17DowngradeSQL+"DROP TABLE scheduled_archive_replicas; DROP TABLE webhook_cursor; ALTER TABLE schedule_pause DROP COLUMN override_time; ALTER TABLE schedule_pause DROP COLUMN override_zone; ALTER TABLE schedule_pause DROP COLUMN override_days; PRAGMA user_version=12;"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = nil
	s, err = Open(statePath)
	if err != nil {
		t.Fatal(err)
	}
	enroll("receiver1")
	check("receiver1", WebhookStatus{Outcome: "none"})
	take("receiver1", "")
	add("settings_updated")
	add("backup_unconfirmed")
	take("receiver1", "backup_unconfirmed")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = nil
	s, err = Open(statePath)
	if err != nil {
		t.Fatal(err)
	}
	enroll("receiver1")
	check("receiver1", WebhookStatus{Outcome: "unconfirmed", Event: "backup_unconfirmed", EventAt: "2026-12-17T12:00:00Z"})
	take("receiver1", "")
	add("backup_sealed")
	enroll("receiver2")
	take("receiver1", "")
	take("receiver2", "")
	add("release_update_available")
	notice := take("receiver2", "release_update_available")
	if err := s.ConfirmWebhookNotice(ctx, "receiver2", notice.ID); err != nil {
		t.Fatal(err)
	}
	check("receiver2", WebhookStatus{Outcome: "delivered", Event: "release_update_available", EventAt: "2026-12-17T12:00:00Z"})
	if _, err := s.ReadWebhookStatus(ctx, "receiver1"); err == nil {
		t.Fatal("former receiver can still read the current status")
	}
	enroll("")
	add("backup_sealed")
	enroll("receiver2")
	take("receiver2", "")
}
