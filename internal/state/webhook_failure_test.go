package state

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Each webhook bookkeeping step reports a failed write instead of moving the
// cursor or outbox forward.
func TestWebhookWritesReportFailures(t *testing.T) {
	s := openTestStore(t, filepath.Join(privateTempDir(t), "webhook.sqlite"))
	ctx := t.Context()
	const receiver = "receiver-1"
	if err := s.EnrollWebhook(ctx, receiver); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for range 2 {
		if err := s.RecordAudit(ctx, "backup_sealed", "", now); err != nil {
			t.Fatal(err)
		}
	}
	trigger := func(name, table, event string) func() {
		t.Helper()
		if _, err := s.db.ExecContext(ctx, `CREATE TRIGGER `+name+` BEFORE `+event+` ON `+table+` BEGIN SELECT RAISE(ABORT, 'write refused'); END`); err != nil {
			t.Fatal(err)
		}
		return func() {
			if _, err := s.db.ExecContext(ctx, "DROP TRIGGER "+name); err != nil {
				t.Fatal(err)
			}
		}
	}
	refused := func(what string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "write refused") {
			t.Errorf("%s: got %v", what, err)
		}
	}

	drop := trigger("no_outbox_update", "webhook_outbox", "UPDATE")
	_, err := s.TakeWebhookBatch(ctx, receiver, now.Unix(), 5)
	refused("claim batch", err)
	refused("confirm outbox item", s.ConfirmWebhookOutbox(ctx, receiver, 1))
	refused("schedule retry", s.RetryWebhookOutbox(ctx, receiver, 1, now.Unix()+60, 0))
	drop()

	drop = trigger("no_cursor_update", "webhook_cursor", "UPDATE")
	_, err = s.TakeWebhookBatch(ctx, receiver, now.Unix(), 5)
	refused("advance cursor for batch", err)
	_, err = s.TakeWebhookNotice(ctx, receiver)
	refused("reserve notice", err)
	drop()

	drop = trigger("no_outbox_insert", "webhook_outbox", "INSERT")
	refused("enqueue with audit", s.RecordAudit(ctx, "backup_sealed", "", now))
	drop()

	drop = trigger("no_cursor_delete", "webhook_cursor", "DELETE")
	refused("remove enrollment", s.EnrollWebhook(ctx, ""))
	drop()

	items, err := s.TakeWebhookBatch(ctx, receiver, now.Unix(), 5)
	if err != nil || len(items) != 2 || items[0].Attempts != 1 {
		t.Fatalf("refused writes changed the outbox: %+v %v", items, err)
	}
	if items, err := s.TakeWebhookBatch(ctx, "", now.Unix(), 5); items != nil || err != nil {
		t.Fatalf("batch for no receiver: %v %v", items, err)
	}
}
