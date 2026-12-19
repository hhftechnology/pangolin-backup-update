package state

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Every change that writes an audit event does it in the same transaction,
// so when the audit write fails the change itself must not be saved.
func TestAuditFailureRollsBackEveryChange(t *testing.T) {
	s := openTestStore(t, filepath.Join(privateTempDir(t), "audit.sqlite"))
	ctx := t.Context()
	now := time.Now()
	scope := strings.Repeat("a", 64)
	digest := strings.Repeat("b", 64)

	source, err := s.PutHost(ctx, stateHostFixture())
	if err != nil {
		t.Fatal(err)
	}
	other := stateHostFixture()
	other.Name, other.IP, other.HostKeyFingerprint = "Second host", "9.9.9.9", "SHA256:"+strings.Repeat("B", 43)
	destination, err := s.PutHost(ctx, other)
	if err != nil {
		t.Fatal(err)
	}
	domain, err := s.PutDomain(ctx, Domain{Name: "app.example.org", Provider: "manual", HostID: source.ID, RecordType: "A", ExpectedIP: source.IP})
	if err != nil {
		t.Fatal(err)
	}
	selection := RehearsalSelection{SourceID: source.ID, DestinationID: destination.ID, DomainIDs: []int64{domain.ID}, DestinationIPv4: destination.IP}
	if _, err := s.SaveRehearsal(ctx, 0, selection); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"sealed", "missing"} {
		if err := s.ReserveScopedStageArchive(ctx, id, now, scope); err != nil {
			t.Fatal(err)
		}
		if err := s.FinishStageArchive(ctx, id, digest, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.ReserveScopedStageArchive(ctx, "pending", now, scope); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReserveAutomaticUpdate(ctx, "1.28.3", now); err != nil {
		t.Fatal(err)
	}
	before, err := s.History(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.db.ExecContext(ctx, `
		CREATE TRIGGER reject_audit BEFORE INSERT ON audit_history BEGIN
			SELECT RAISE(ABORT, 'audit unavailable');
		END
	`); err != nil {
		t.Fatal(err)
	}
	third := stateHostFixture()
	third.Name, third.IP, third.HostKeyFingerprint = "Third host", "1.1.1.1", "SHA256:"+strings.Repeat("C", 43)
	failures := map[string]func() error{
		"add host":    func() error { _, err := s.PutHost(ctx, third); return err },
		"delete host": func() error { return s.DeleteHostAtRevision(ctx, destination.ID, destination.Revision) },
		"save rehearsal": func() error {
			_, err := s.SaveRehearsal(ctx, 1, selection)
			return err
		},
		"pause schedule": func() error { _, err := s.SetSchedulePause(ctx, 0, true, now); return err },
		"change cadence": func() error {
			_, err := s.SetScheduleCadence(ctx, 0, ScheduleCadence{Time: "03:30", Timezone: "UTC"}, now)
			return err
		},
		"finish update":     func() error { return s.FinishAutomaticUpdate(ctx, "1.28.3", now, UpdateUnavailable, nil) },
		"record event":      func() error { return s.RecordAudit(ctx, "backup_stale", "", now) },
		"protect archive":   func() error { return s.SetStageArchiveProtection(ctx, "sealed", digest, true) },
		"retire archive":    func() error { return s.RetireMissingArchive(ctx, "missing", scope, digest, now) },
		"finish archive":    func() error { return s.FinishStageArchive(ctx, "pending", digest, now) },
		"sweep interrupted": func() error { _, err := s.SweepInterruptedArchives(ctx, now.Add(48*time.Hour)); return err },
	}
	for name, change := range failures {
		if err := change(); err == nil || !strings.Contains(err.Error(), "audit unavailable") {
			t.Errorf("%s did not stop on its audit event: %v", name, err)
		}
	}

	if _, err := s.db.ExecContext(ctx, "DROP TRIGGER reject_audit"); err != nil {
		t.Fatal(err)
	}
	after, err := s.History(ctx, 100)
	if err != nil || len(after) != len(before) {
		t.Fatalf("audit history changed: %d before, %d after, %v", len(before), len(after), err)
	}
	hosts, err := s.Hosts(ctx)
	if err != nil || len(hosts) != 2 {
		t.Fatalf("host change survived a failed audit: %d hosts, %v", len(hosts), err)
	}
	draft, err := s.Rehearsal(ctx)
	if err != nil || draft == nil || draft.Revision != 1 {
		t.Fatalf("rehearsal change survived a failed audit: %+v, %v", draft, err)
	}
	pause, err := s.SchedulePause(ctx)
	if err != nil || pause.Paused {
		t.Fatalf("schedule pause survived a failed audit: %+v, %v", pause, err)
	}
	for id, want := range map[string]string{"sealed": "sealed", "missing": "sealed", "pending": "reserved"} {
		entry, err := s.StageArchiveEntryByID(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if entry.Status != want || entry.Protected {
			t.Errorf("archive %s changed after a failed audit: %+v", id, entry)
		}
	}
}
