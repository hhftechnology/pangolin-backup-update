package state

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFinishAutomaticUpdateRefusals(t *testing.T) {
	s := openTestStore(t, filepath.Join(privateTempDir(t), "update.sqlite"))
	ctx := t.Context()
	now := time.Now().Truncate(time.Second)
	if _, err := s.ReserveAutomaticUpdate(ctx, "1.28.3", now); err != nil {
		t.Fatal(err)
	}
	ok := &AutomaticUpdateSuccess{Verified: now, Tag: "1.28.4", Comparison: "update_available"}
	for name, err := range map[string]error{
		"success without comparison": s.FinishAutomaticUpdate(ctx, "1.28.3", now, UpdateSucceeded, nil),
		"failure with comparison":    s.FinishAutomaticUpdate(ctx, "1.28.3", now, UpdateRateLimited, ok),
		"other attempt":              s.FinishAutomaticUpdate(ctx, "1.28.3", now.Add(-time.Hour), UpdateSucceeded, ok),
	} {
		if err == nil {
			t.Errorf("%s: recorded", name)
		}
	}
	if _, err := s.db.ExecContext(ctx, `CREATE TRIGGER no_update_record BEFORE UPDATE ON automatic_update BEGIN SELECT RAISE(ABORT, 'write refused'); END`); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishAutomaticUpdate(ctx, "1.28.3", now, UpdateSucceeded, ok); err == nil || !strings.Contains(err.Error(), "write refused") {
		t.Fatalf("finish ignored a failed write: %v", err)
	}
	if _, err := s.db.ExecContext(ctx, "DROP TRIGGER no_update_record"); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishAutomaticUpdate(ctx, "1.28.3", now, UpdateSucceeded, ok); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishAutomaticUpdate(ctx, "1.28.3", now, UpdateSucceeded, ok); err == nil {
		t.Fatal("finished the same reservation twice")
	}
}
