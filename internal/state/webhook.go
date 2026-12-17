package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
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
		_, err := s.db.ExecContext(ctx, "DELETE FROM webhook_cursor WHERE id=1")
		if err != nil {
			return fmt.Errorf("remove webhook enrollment: %w", err)
		}
		return nil
	}
	_, err := s.db.ExecContext(ctx, `
 INSERT INTO webhook_cursor(id,receiver,cursor) SELECT 1,?,coalesce(max(id),0) FROM audit_history WHERE true
 ON CONFLICT(id) DO UPDATE SET receiver=excluded.receiver,cursor=excluded.cursor,last_outcome='none'
 WHERE webhook_cursor.receiver!=excluded.receiver
 `, receiver)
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

// WebhookStatus is a display-safe projection of the latest persisted attempt.
// The timestamp belongs to the audit event, not the transport attempt or receipt.
type WebhookStatus struct {
	Outcome string `json:"outcome"`
	Event   string `json:"event,omitempty"`
	EventAt string `json:"eventAt,omitempty"`
}

func (s *Store) ReadWebhookStatus(ctx context.Context, receiver string) (WebhookStatus, error) {
	var status WebhookStatus
	var event, at sql.NullString
	err := s.db.QueryRowContext(ctx, `
	 SELECT w.last_outcome, a.action, a.occurred_at FROM webhook_cursor w
	 LEFT JOIN audit_history a ON w.last_outcome != 'none' AND a.id=w.cursor
	   AND a.action IN ('backup_sealed','backup_unconfirmed','scheduled_backup_sealed','scheduled_backup_unconfirmed','release_update_available','release_check_unavailable')
	 WHERE w.id=1 AND w.receiver=?
	`, receiver).Scan(&status.Outcome, &event, &at)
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
