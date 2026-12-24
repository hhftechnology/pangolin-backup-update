package state

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func sessionHash(n int) string { return fmt.Sprintf("%063x", n) + "a" }

func TestOperatorSessionsAreHashedRevocableAndBounded(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(privateTempDir(t), "state.sqlite")
	s := openTestStore(t, path)
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	if err := s.CreateOperatorSession(ctx, "not-a-hash", now, now.Add(time.Hour)); !errors.Is(err, ErrInvalidSettings) {
		t.Fatalf("raw id accepted: %v", err)
	}
	if err := s.CreateOperatorSession(ctx, sessionHash(1), now, now); !errors.Is(err, ErrInvalidSettings) {
		t.Fatalf("expired session accepted: %v", err)
	}
	if err := s.CreateOperatorSession(ctx, sessionHash(1), now, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, err := s.OperatorSession(ctx, sessionHash(1), now.Add(time.Minute))
	if err != nil || !got.ExpiresAt.Equal(now.Add(time.Hour)) || !got.CreatedAt.Equal(now) {
		t.Fatalf("read %+v %v", got, err)
	}
	if _, err := s.OperatorSession(ctx, strings.ToUpper(sessionHash(1)), now); !errors.Is(err, ErrNoOperatorSession) {
		t.Fatalf("non-canonical hash matched: %v", err)
	}
	if err := s.TouchOperatorSession(ctx, sessionHash(1), now.Add(30*time.Minute), now.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, err := s.OperatorSession(ctx, sessionHash(1), now.Add(90*time.Minute)); err != nil || !got.LastSeenAt.Equal(now.Add(30*time.Minute)) {
		t.Fatalf("touched session %+v %v", got, err)
	}
	if err := s.TouchOperatorSession(ctx, sessionHash(2), now, now.Add(time.Hour)); !errors.Is(err, ErrNoOperatorSession) {
		t.Fatalf("unknown session touched: %v", err)
	}
	if err := s.TouchOperatorSession(ctx, "bad", now, now.Add(time.Hour)); !errors.Is(err, ErrNoOperatorSession) {
		t.Fatalf("invalid hash touched: %v", err)
	}
	// Expiry deletes the row on read.
	if _, err := s.OperatorSession(ctx, sessionHash(1), now.Add(3*time.Hour)); !errors.Is(err, ErrNoOperatorSession) {
		t.Fatalf("expired session returned: %v", err)
	}
	if removed, err := s.DeleteOperatorSession(ctx, sessionHash(1)); err != nil || removed {
		t.Fatalf("expired session still stored: %v %v", removed, err)
	}

	for i := range MaxOperatorSessions + 3 {
		at := now.Add(time.Duration(i) * time.Second)
		if err := s.CreateOperatorSession(ctx, sessionHash(100+i), at, at.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	var count int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM operator_sessions").Scan(&count); err != nil || count != MaxOperatorSessions {
		t.Fatalf("kept %d sessions: %v", count, err)
	}
	if _, err := s.OperatorSession(ctx, sessionHash(100), now.Add(time.Minute)); !errors.Is(err, ErrNoOperatorSession) {
		t.Fatalf("oldest session kept beyond the limit: %v", err)
	}
	newest := sessionHash(100 + MaxOperatorSessions + 2)
	if removed, err := s.DeleteOperatorSession(ctx, newest); err != nil || !removed {
		t.Fatalf("revoke: %v %v", removed, err)
	}
	if _, err := s.OperatorSession(ctx, newest, now.Add(time.Minute)); !errors.Is(err, ErrNoOperatorSession) {
		t.Fatalf("revoked session returned: %v", err)
	}
	if removed, err := s.DeleteOperatorSession(ctx, "bad"); err != nil || removed {
		t.Fatalf("invalid hash revoked: %v %v", removed, err)
	}

	// Sessions survive a restart, and a v19 database gains the table.
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openTestStore(t, path)
	if _, err := s.OperatorSession(ctx, sessionHash(101), now.Add(time.Minute)); !errors.Is(err, ErrNoOperatorSession) && err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, "DROP TABLE operator_sessions; PRAGMA user_version = 19"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openTestStore(t, path)
	if err := s.CreateOperatorSession(ctx, sessionHash(7), now, now.Add(time.Hour)); err != nil {
		t.Fatalf("migrated store: %v", err)
	}
}

func TestOperatorSessionsFailClosedOnAClosedStore(t *testing.T) {
	s := openTestStore(t, filepath.Join(privateTempDir(t), "state.sqlite"))
	now := time.Now()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateOperatorSession(t.Context(), sessionHash(1), now, now.Add(time.Hour)); err == nil {
		t.Error("create on closed store")
	}
	if _, err := s.OperatorSession(t.Context(), sessionHash(1), now); err == nil || errors.Is(err, ErrNoOperatorSession) {
		t.Errorf("read on closed store: %v", err)
	}
	if err := s.TouchOperatorSession(t.Context(), sessionHash(1), now, now.Add(time.Hour)); err == nil {
		t.Error("touch on closed store")
	}
	if _, err := s.DeleteOperatorSession(t.Context(), sessionHash(1)); err == nil {
		t.Error("delete on closed store")
	}
}
