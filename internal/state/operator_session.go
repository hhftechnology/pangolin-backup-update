package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Operator browser sessions. Only the SHA-256 of the random session id is
// stored, so a copy of the database cannot be used to sign in.
const operatorSessionSchema = `
 CREATE TABLE IF NOT EXISTS operator_sessions (
  id_hash TEXT PRIMARY KEY CHECK(length(id_hash) = 64 AND id_hash NOT GLOB '*[^0-9a-f]*'),
  created_at_ms INTEGER NOT NULL CHECK(created_at_ms > 0),
  last_seen_at_ms INTEGER NOT NULL CHECK(last_seen_at_ms >= created_at_ms),
  expires_at_ms INTEGER NOT NULL CHECK(expires_at_ms > created_at_ms)
 ) STRICT;
`

// MaxOperatorSessions bounds how many signed-in browsers are kept. Signing in
// once more drops the least recently used session.
const MaxOperatorSessions = 32

// ErrNoOperatorSession means the session id is unknown, revoked or expired.
var ErrNoOperatorSession = errors.New("operator session not found")

// OperatorSession is one signed-in browser.
type OperatorSession struct {
	CreatedAt  time.Time
	LastSeenAt time.Time
	ExpiresAt  time.Time
}

func validSessionHash(idHash string) bool {
	if len(idHash) != 64 {
		return false
	}
	for i := range len(idHash) {
		c := idHash[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func upgradeToV20(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, operatorSessionSchema); err != nil {
		return fmt.Errorf("create operator session schema: %w", err)
	}
	if _, err := tx.ExecContext(ctx, "PRAGMA user_version = 20"); err != nil {
		return fmt.Errorf("mark operator session schema: %w", err)
	}
	return nil
}

// CreateOperatorSession stores a new session by the hash of its id. Expired
// sessions are removed, and the oldest ones beyond MaxOperatorSessions too.
func (s *Store) CreateOperatorSession(ctx context.Context, idHash string, now, expires time.Time) (resultErr error) {
	if !validSessionHash(idHash) || !expires.After(now) {
		return ErrInvalidSettings
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin operator session: %w", err)
	}
	defer finishTx(tx, &resultErr)
	if _, err := tx.ExecContext(ctx, "DELETE FROM operator_sessions WHERE expires_at_ms <= ?", now.UnixMilli()); err != nil {
		return fmt.Errorf("remove expired operator sessions: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO operator_sessions (id_hash, created_at_ms, last_seen_at_ms, expires_at_ms) VALUES (?, ?, ?, ?)`,
		idHash, now.UnixMilli(), now.UnixMilli(), expires.UnixMilli()); err != nil {
		return fmt.Errorf("save operator session: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM operator_sessions WHERE id_hash IN (
	  SELECT id_hash FROM operator_sessions ORDER BY last_seen_at_ms DESC, created_at_ms DESC LIMIT -1 OFFSET ?)`, MaxOperatorSessions); err != nil {
		return fmt.Errorf("limit operator sessions: %w", err)
	}
	return tx.Commit()
}

// OperatorSession returns a live session. An expired one is deleted.
func (s *Store) OperatorSession(ctx context.Context, idHash string, now time.Time) (OperatorSession, error) {
	if !validSessionHash(idHash) {
		return OperatorSession{}, ErrNoOperatorSession
	}
	var created, seen, expires int64
	err := s.db.QueryRowContext(ctx, "SELECT created_at_ms, last_seen_at_ms, expires_at_ms FROM operator_sessions WHERE id_hash = ?", idHash).
		Scan(&created, &seen, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return OperatorSession{}, ErrNoOperatorSession
	}
	if err != nil {
		return OperatorSession{}, fmt.Errorf("read operator session: %w", err)
	}
	if expires <= now.UnixMilli() {
		if _, err := s.DeleteOperatorSession(ctx, idHash); err != nil {
			return OperatorSession{}, err
		}
		return OperatorSession{}, ErrNoOperatorSession
	}
	return OperatorSession{CreatedAt: time.UnixMilli(created).UTC(), LastSeenAt: time.UnixMilli(seen).UTC(), ExpiresAt: time.UnixMilli(expires).UTC()}, nil
}

// TouchOperatorSession records activity and moves the idle expiry, never past
// the absolute limit the caller passes.
func (s *Store) TouchOperatorSession(ctx context.Context, idHash string, now, expires time.Time) error {
	if !validSessionHash(idHash) {
		return ErrNoOperatorSession
	}
	result, err := s.db.ExecContext(ctx, `UPDATE operator_sessions SET last_seen_at_ms = max(last_seen_at_ms, ?), expires_at_ms = ?
	  WHERE id_hash = ? AND expires_at_ms > ? AND ? > created_at_ms`, now.UnixMilli(), expires.UnixMilli(), idHash, now.UnixMilli(), expires.UnixMilli())
	if err != nil {
		return fmt.Errorf("update operator session: %w", err)
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return ErrNoOperatorSession
	}
	return nil
}

// DeleteOperatorSession revokes one session and reports whether it existed.
func (s *Store) DeleteOperatorSession(ctx context.Context, idHash string) (bool, error) {
	if !validSessionHash(idHash) {
		return false, nil
	}
	result, err := s.db.ExecContext(ctx, "DELETE FROM operator_sessions WHERE id_hash = ?", idHash)
	if err != nil {
		return false, fmt.Errorf("revoke operator session: %w", err)
	}
	n, err := result.RowsAffected()
	return err == nil && n == 1, err
}
