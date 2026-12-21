package state

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRecordAuditAndHistoryPages(t *testing.T) {
	t.Parallel()
	s := openTestStore(t, filepath.Join(privateTempDir(t), "audit.sqlite"))
	ctx := t.Context()
	if !ValidAuditAction("backup_stale") || ValidAuditAction("not_an_action") {
		t.Fatal("audit action list is wrong")
	}
	if err := s.RecordAudit(ctx, "not_an_action", "", time.Time{}); err == nil {
		t.Fatal("unknown action recorded")
	}
	if err := s.RecordAudit(ctx, "backup_stale", strings.Repeat("x", 129), time.Time{}); err == nil {
		t.Fatal("oversized subject recorded")
	}
	if err := s.RecordAudit(ctx, "backup_stale", "line\nbreak", time.Time{}); err == nil {
		t.Fatal("control characters recorded")
	}
	for i := range 5 {
		action := "backup_stale"
		if i%2 == 1 {
			action = "migration_started"
		}
		if err := s.RecordAudit(ctx, action, "event", time.Time{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := s.HistoryPage(ctx, 0, "", 0); !errors.Is(err, ErrInvalidLimit) {
		t.Fatalf("zero limit: %v", err)
	}
	if page, more, err := s.HistoryPage(ctx, 0, "unknown_action", 10); err != nil || more || len(page) != 0 {
		t.Fatalf("unknown filter: %v %v %v", page, more, err)
	}
	first, more, err := s.HistoryPage(ctx, 0, "", 2)
	if err != nil || !more || len(first) != 2 || first[0].ID <= first[1].ID {
		t.Fatalf("first page %+v %v %v", first, more, err)
	}
	second, _, err := s.HistoryPage(ctx, first[1].ID, "", 2)
	if err != nil || len(second) != 2 || second[0].ID >= first[1].ID {
		t.Fatalf("second page %+v %v", second, err)
	}
	filtered, more, err := s.HistoryPage(ctx, 0, "migration_started", 10)
	if err != nil || more || len(filtered) != 2 {
		t.Fatalf("filtered %+v %v %v", filtered, more, err)
	}
	for _, entry := range filtered {
		if entry.Action != "migration_started" || entry.Subject != "event" {
			t.Fatalf("filter leaked %+v", entry)
		}
	}

	if err := s.SetAuditRetention(99); err == nil {
		t.Fatal("retention below 100 accepted")
	}
	if err := s.SetAuditRetention(10001); err == nil {
		t.Fatal("retention above 10000 accepted")
	}
	if err := s.SetAuditRetention(100); err != nil || s.auditLimit() != 100 {
		t.Fatalf("retention not applied: %v", err)
	}
	if page, _, err := s.HistoryPage(ctx, 0, "", 5000); err != nil || len(page) > 100 {
		t.Fatalf("page ignored the retention cap: %d %v", len(page), err)
	}
	var none *Store
	if none.auditLimit() != maxHistory {
		t.Fatal("nil store limit")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.RecordAudit(cancelled, "backup_stale", "", time.Time{}); err == nil {
		t.Fatal("cancelled audit write succeeded")
	}
	if _, _, err := s.HistoryPage(cancelled, 0, "", 5); err == nil {
		t.Fatal("cancelled history read succeeded")
	}
}

func TestSweepAndManualStageEdges(t *testing.T) {
	t.Parallel()
	s := openTestStore(t, filepath.Join(privateTempDir(t), "sweep.sqlite"))
	ctx := t.Context()
	if n, err := s.SweepInterruptedArchives(ctx, time.Time{}); err != nil || n != 0 {
		t.Fatalf("empty sweep %d %v", n, err)
	}
	if id, err := s.ActiveManualStageID(ctx, ""); err != nil || id != "" {
		t.Fatalf("disabled manual stage %q %v", id, err)
	}
	if _, err := s.AllocateManualStageID(ctx, "scheduled-pangolin-20261219", time.Time{}); err == nil {
		t.Fatal("scheduled id accepted as a manual base")
	}
	if _, err := s.AllocateManualStageID(ctx, "Bad", time.Time{}); err == nil {
		t.Fatal("invalid base accepted")
	}
	if err := s.AcknowledgeStageArchive(ctx, "Bad", time.Time{}); err == nil {
		t.Fatal("invalid id acknowledged")
	}
	if err := s.AcknowledgeStageArchive(ctx, "never-used", time.Time{}); err == nil {
		t.Fatal("missing attempt acknowledged")
	}
	long := strings.Repeat("m", 60)
	if err := s.ReserveStageArchive(ctx, long, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AllocateManualStageID(ctx, long, time.Time{}); err == nil || !strings.Contains(err.Error(), "still running") {
		t.Fatalf("allocated while the attempt runs: %v", err)
	}
	if err := s.FinishStageArchive(ctx, long, strings.Repeat("a", 64), time.Now()); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	next, err := s.AllocateManualStageID(ctx, long, at)
	if err != nil || len(next) > 63 || !strings.HasPrefix(next, "manual-"+long[:38]) {
		t.Fatalf("long base allocation %q %v", next, err)
	}
	if active, err := s.ActiveManualStageID(ctx, long); err != nil || active != next {
		t.Fatalf("active %q %v", active, err)
	}
	// The new ID has not been used, so asking again returns it unchanged.
	if again, err := s.AllocateManualStageID(ctx, long, at); err != nil || again != next {
		t.Fatalf("unused id not reused: %q %v", again, err)
	}
	if err := s.ReserveStageArchive(ctx, next, at); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishStageArchive(ctx, next, strings.Repeat("b", 64), at); err != nil {
		t.Fatal(err)
	}
	// The same second already has an archive, so the next ID gets a suffix.
	suffixed, err := s.AllocateManualStageID(ctx, long, at)
	if err != nil || suffixed != next+"-2" {
		t.Fatalf("suffixed id %q %v", suffixed, err)
	}
}
