package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

const webhookSchema = `
 CREATE TABLE webhook_cursor (
  id INTEGER PRIMARY KEY CHECK(id=1), receiver TEXT NOT NULL,
  cursor INTEGER NOT NULL CHECK(cursor >= 0),
  last_outcome TEXT NOT NULL DEFAULT 'none' CHECK(last_outcome IN ('none','unconfirmed','delivered'))
 ) STRICT;
 PRAGMA user_version=13;
`

// EnrollWebhook starts a changed receiver at today's audit tail without backfill.
func (s *Store) EnrollWebhook(ctx context.Context, receiver string) error {
	if receiver == "" {
		_, err := s.db.ExecContext(ctx, "DELETE FROM webhook_cursor WHERE id=1; DELETE FROM webhook_outbox;")
		if err != nil {
			return fmt.Errorf("remove webhook enrollment: %w", err)
		}
		return nil
	}
	_, err := s.db.ExecContext(ctx, `
 INSERT INTO webhook_cursor(id,receiver,cursor) SELECT 1,?,coalesce(max(id),0) FROM audit_history WHERE true
 ON CONFLICT(id) DO UPDATE SET receiver=excluded.receiver,cursor=excluded.cursor,last_outcome='none'
 WHERE webhook_cursor.receiver!=excluded.receiver;
 DELETE FROM webhook_outbox WHERE receiver != ?;
 `, receiver, receiver)
	if err != nil {
		return fmt.Errorf("enroll webhook: %w", err)
	}
	return nil
}

// TakeWebhookNotice uses a durable reservation before network I/O. The cursor
// advances before a send so an interrupted or uncertain delivery never replays.
func (s *Store) TakeWebhookNotice(ctx context.Context, receiver string) (_ *Entry, resultErr error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin webhook reservation: %w", err)
	}
	defer finishTx(tx, &resultErr)
	var notice Entry
	err = tx.QueryRowContext(ctx, `
 SELECT id,occurred_at,action FROM audit_history
 WHERE id > (SELECT cursor FROM webhook_cursor WHERE id=1 AND receiver=?)
 AND action IN ('backup_sealed','backup_unconfirmed','scheduled_backup_sealed','scheduled_backup_unconfirmed','release_update_available','release_check_unavailable')
 ORDER BY id LIMIT 1
 `, receiver).Scan(&notice.ID, &notice.At, &notice.Action)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read webhook candidate: %w", err)
	}
	result, err := tx.ExecContext(ctx,
		"UPDATE webhook_cursor SET cursor=?,last_outcome='unconfirmed' WHERE id=1 AND receiver=? AND cursor<?",
		notice.ID, receiver, notice.ID)
	if err != nil {
		return nil, fmt.Errorf("reserve webhook candidate: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("read webhook reservation result: %w", err)
	}
	if rows != 1 {
		return nil, nil
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit webhook reservation: %w", err)
	}
	return &notice, nil
}

func (s *Store) ConfirmWebhookNotice(ctx context.Context, receiver string, id int64) error {
	_, err := s.db.ExecContext(ctx, "UPDATE webhook_cursor SET last_outcome='delivered' WHERE id=1 AND receiver=? AND cursor=?", receiver, id)
	if err != nil {
		return fmt.Errorf("confirm webhook delivery: %w", err)
	}
	return nil
}

// WebhookOutboxItem represents one queued notification event in webhook_outbox (M-12).
type WebhookOutboxItem struct {
	Entry
	Attempts int
}

// TakeWebhookBatch claims up to limit due outbox notifications for receiver,
// incrementing attempts and marking them inflight before network I/O (M-12).
func (s *Store) TakeWebhookBatch(ctx context.Context, receiver string, nowUnix int64, limit int) (_ []WebhookOutboxItem, resultErr error) {
	if receiver == "" || limit <= 0 {
		return nil, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin webhook batch claim: %w", err)
	}
	defer finishTx(tx, &resultErr)

	// Sync any eligible audit rows appended directly beyond cursor (e.g. legacy callers).
	if _, err := tx.ExecContext(ctx, `
	 INSERT OR IGNORE INTO webhook_outbox (audit_id, receiver, occurred_at, action, subject, attempts, next_attempt_at, status)
	 SELECT a.id, ?, a.occurred_at, a.action, a.subject, 0, 0, 'pending'
	 FROM audit_history a
	 JOIN webhook_cursor w ON w.id = 1 AND w.receiver = ?
	 WHERE a.id > w.cursor AND a.action IN (
	  'backup_sealed','backup_unconfirmed','backup_interrupted',
	  'scheduled_backup_sealed','scheduled_backup_unconfirmed','scheduled_backup_skipped','backup_stale',
	  'archive_quarantined','quarantine_deleted','recovery_receipt_recorded','rescue_stage_approved',
	  'schedule_paused','schedule_resumed','release_update_available','release_check_unavailable'
	 )
	`, receiver, receiver); err != nil {
		return nil, fmt.Errorf("sync webhook outbox: %w", err)
	}

	rows, err := tx.QueryContext(ctx, `
	 SELECT audit_id, occurred_at, action, subject, attempts
	 FROM webhook_outbox
	 WHERE receiver = ? AND (
	  (status = 'pending' AND next_attempt_at <= ?) OR
	  (status = 'inflight' AND next_attempt_at > 0 AND next_attempt_at <= ?)
	 )
	 ORDER BY audit_id ASC LIMIT ?
	`, receiver, nowUnix, nowUnix, limit)
	if err != nil {
		return nil, fmt.Errorf("query webhook outbox batch: %w", err)
	}
	var items []WebhookOutboxItem
	for rows.Next() {
		var item WebhookOutboxItem
		if err := rows.Scan(&item.ID, &item.At, &item.Action, &item.Subject, &item.Attempts); err != nil {
			_ = rows.Close()
			return nil, err
		}
		items = append(items, item)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, nil
	}
	var maxID int64
	for i := range items {
		items[i].Attempts++
		if items[i].ID > maxID {
			maxID = items[i].ID
		}
		if _, err := tx.ExecContext(ctx, `
		 UPDATE webhook_outbox SET status = 'inflight', attempts = ?, next_attempt_at = ?
		 WHERE audit_id = ? AND receiver = ?
		`, items[i].Attempts, nowUnix+60, items[i].ID, receiver); err != nil {
			return nil, fmt.Errorf("mark webhook outbox inflight: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `
	 UPDATE webhook_cursor
	 SET cursor = max(cursor, ?), last_outcome = 'unconfirmed'
	 WHERE id = 1 AND receiver = ?
	`, maxID, receiver); err != nil {
		return nil, fmt.Errorf("advance webhook cursor for batch: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit webhook batch claim: %w", err)
	}
	return items, nil
}

// ConfirmWebhookOutbox marks an outbox notification delivered and updates cursor status.
func (s *Store) ConfirmWebhookOutbox(ctx context.Context, receiver string, auditID int64) (resultErr error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin webhook outbox confirm: %w", err)
	}
	defer finishTx(tx, &resultErr)
	if _, err := tx.ExecContext(ctx, `
	 UPDATE webhook_outbox SET status = 'delivered', next_attempt_at = 0 WHERE audit_id = ? AND receiver = ?
	`, auditID, receiver); err != nil {
		return fmt.Errorf("confirm webhook outbox item: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
	 UPDATE webhook_cursor SET last_outcome = 'delivered', cursor = max(cursor, ?)
	 WHERE id = 1 AND receiver = ? AND NOT EXISTS (
	  SELECT 1 FROM webhook_outbox WHERE receiver = ? AND status IN ('pending', 'inflight', 'failed') AND audit_id >= ?
	 )
	`, auditID, receiver, receiver, auditID); err != nil {
		return fmt.Errorf("update webhook cursor delivered state: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit webhook outbox confirm: %w", err)
	}
	return nil
}

// RetryWebhookOutbox schedules a failed delivery for retry or marks it terminally failed.
func (s *Store) RetryWebhookOutbox(ctx context.Context, receiver string, auditID int64, nextAttemptAt int64, maxAttempts int) error {
	if maxAttempts <= 0 {
		maxAttempts = 1
	}
	_, err := s.db.ExecContext(ctx, `
	 UPDATE webhook_outbox
	 SET status = CASE WHEN attempts >= ? THEN 'failed' ELSE 'pending' END,
	     next_attempt_at = CASE WHEN attempts >= ? THEN 0 ELSE ? END
	 WHERE audit_id = ? AND receiver = ?
	`, maxAttempts, maxAttempts, nextAttemptAt, auditID, receiver)
	if err != nil {
		return fmt.Errorf("schedule webhook retry: %w", err)
	}
	return nil
}

// WebhookStatus is a display-safe projection of the latest persisted attempt.
// The timestamp belongs to the audit event, not the transport attempt or receipt.
type WebhookStatus struct {
	Outcome string `json:"outcome"`
	Event   string `json:"event,omitempty"`
	EventAt string `json:"eventAt,omitempty"`
	Pending int    `json:"pending,omitempty"`
}

func (s *Store) ReadWebhookStatus(ctx context.Context, receiver string) (WebhookStatus, error) {
	var status WebhookStatus
	var event, at sql.NullString
	err := s.db.QueryRowContext(ctx, `
	 SELECT w.last_outcome, a.action, a.occurred_at,
	  (SELECT count(*) FROM webhook_outbox o WHERE o.receiver = w.receiver AND o.status IN ('pending', 'inflight'))
	 FROM webhook_cursor w
	 LEFT JOIN audit_history a ON w.last_outcome != 'none' AND a.id=w.cursor
	   AND a.action IN (
	    'backup_sealed','backup_unconfirmed','backup_interrupted',
	    'scheduled_backup_sealed','scheduled_backup_unconfirmed','scheduled_backup_skipped','backup_stale',
	    'archive_quarantined','quarantine_deleted','recovery_receipt_recorded','rescue_stage_approved',
	    'schedule_paused','schedule_resumed','release_update_available','release_check_unavailable'
	   )
	 WHERE w.id=1 AND w.receiver=?
	`, receiver).Scan(&status.Outcome, &event, &at, &status.Pending)
	if err != nil {
		return WebhookStatus{}, fmt.Errorf("read notification delivery state: %w", err)
	}
	switch status.Outcome {
	case "none", "unconfirmed", "delivered":
	default:
		return WebhookStatus{}, ErrIntegrity
	}
	status.Event, status.EventAt = event.String, at.String
	return status, nil
}

// WebhookAttempt is a redacted delivery record for the current enrollment.
type WebhookAttempt struct {
	EventID       int64  `json:"eventId"`
	Action        string `json:"action"`
	OccurredAt    string `json:"occurredAt"`
	Attempts      int    `json:"attempts"`
	Status        string `json:"status"`
	NextAttemptAt string `json:"nextAttemptAt,omitempty"`
}

func (s *Store) ReadWebhookAttempts(ctx context.Context, receiver string) (_ []WebhookAttempt, resultErr error) {
	rows, err := s.db.QueryContext(ctx, `
	 SELECT o.audit_id, o.action, o.occurred_at, o.attempts, o.status, o.next_attempt_at
	 FROM webhook_outbox o
	 JOIN webhook_cursor w ON w.id=1 AND o.receiver=w.receiver
	 WHERE w.receiver=?
	 ORDER BY o.audit_id DESC LIMIT 10
	`, receiver)
	if err != nil {
		return nil, fmt.Errorf("read notification attempts: %w", err)
	}
	defer func() { resultErr = errors.Join(resultErr, rows.Close()) }()
	items := make([]WebhookAttempt, 0, 10)
	for rows.Next() {
		var item WebhookAttempt
		var next int64
		if err := rows.Scan(&item.EventID, &item.Action, &item.OccurredAt, &item.Attempts, &item.Status, &next); err != nil {
			return nil, fmt.Errorf("read notification attempt: %w", err)
		}
		if item.Status == "pending" && next > 0 {
			item.NextAttemptAt = time.Unix(next, 0).UTC().Format(time.RFC3339)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read notification attempts: %w", err)
	}
	return items, nil
}
