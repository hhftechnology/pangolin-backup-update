package migration

import (
	"strings"
	"testing"
	"time"
)

func TestAuthorizeCutover(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 17, 7, 0, 0, 0, time.UTC)
	New := func() (Evidence, Approval) {
		e := Evidence{PlanDigest: strings.Repeat("a", 64), ArchiveDigest: strings.Repeat("b", 64), Completed: now.Add(-10 * time.Minute)}
		for _, check := range requiredChecks {
			e.Results = append(e.Results, Result{check, true})
		}
		return e, Approval{e.PlanDigest, e.ArchiveDigest, now.Add(-5 * time.Minute), now.Add(5 * time.Minute)}
	}

	e, a := New()
	if err := AuthorizeCutover(now, e, a); err != nil {
		t.Fatalf("verified plan denied: %v", err)
	}
	for _, tc := range []struct {
		name string
		edit func(*Evidence, *Approval)
	}{
		{"an unapproved plan", func(_ *Evidence, a *Approval) { a.PlanDigest = strings.Repeat("c", 64) }},
		{"an unapproved archive", func(_ *Evidence, a *Approval) { a.ArchiveDigest = strings.Repeat("c", 64) }},
		{"malformed evidence", func(e *Evidence, _ *Approval) { e.ArchiveDigest = "bad digest" }},
		{"partial checks", func(e *Evidence, _ *Approval) { e.Results = e.Results[:len(e.Results)-1] }},
		{"duplicate checks", func(e *Evidence, _ *Approval) { e.Results[0] = e.Results[1] }},
		{"unknown check", func(e *Evidence, _ *Approval) { e.Results[0] = Result{"unexpected", true} }},
		{"failed CrowdSec", func(e *Evidence, _ *Approval) {
			for i := range e.Results {
				if e.Results[i].Check == CheckCrowdSec {
					e.Results[i].Passed = false
				}
			}
		}},
		{"expired approval", func(_ *Evidence, a *Approval) { a.Expires = now }},
		{"overlong approval", func(_ *Evidence, a *Approval) { a.Expires = now.Add(time.Hour) }},
		{"future approval", func(_ *Evidence, a *Approval) { a.Granted = now.Add(time.Minute) }},
		{"approval before rehearsal", func(_ *Evidence, a *Approval) { a.Granted = now.Add(-time.Hour) }},
		{"stale rehearsal", func(e *Evidence, _ *Approval) { e.Completed = now.Add(-3 * time.Hour) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, a := New()
			tc.edit(&e, &a)
			if err := AuthorizeCutover(now, e, a); err == nil {
				t.Fatal("cutover allowed without current verified evidence")
			}
		})
	}
}

func TestRecoveryKeepsNewWrites(t *testing.T) {
	if RecoveryAfterFailure(false) != ReconcileData {
		t.Fatal("must not restart source without proving destination was read-only")
	}
	if RecoveryAfterFailure(true) != RecoverSource {
		t.Fatal("expected source recovery when destination never took writes")
	}
}
