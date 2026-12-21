//go:build linux

package controller

import (
	"context"
	"errors"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

// alteredInventory changes what the saved inventory reports, the way an edit
// or a failed read would between the review and the move.
type alteredInventory struct {
	inventoryStore
	host    func(state.Host) (state.Host, error)
	domains func([]state.Domain) ([]state.Domain, error)
}

func (a alteredInventory) Host(ctx context.Context, id int64) (state.Host, error) {
	h, err := a.inventoryStore.Host(ctx, id)
	if err != nil || a.host == nil {
		return h, err
	}
	return a.host(h)
}

func (a alteredInventory) Domains(ctx context.Context) ([]state.Domain, error) {
	d, err := a.inventoryStore.Domains(ctx)
	if err != nil || a.domains == nil {
		return d, err
	}
	return a.domains(d)
}

// A move plan is only built while everything the review saw still holds.
func TestMovePlanRefusesChangedInventory(t *testing.T) {
	f := newMigrationFlow(t)
	f.gate(t)
	ctx := t.Context()
	draft, err := f.e.db.Rehearsal(ctx)
	if err != nil || draft == nil {
		t.Fatalf("draft: %v", err)
	}
	f.e.jobs.Lock()
	review := f.e.jobs.review
	f.e.jobs.Unlock()
	if _, ok := f.e.movePlan(ctx, draft, review, f.dashboard); !ok {
		t.Fatal("fixture move plan was refused")
	}
	original := f.e.db
	failed := errors.New("read failed")
	for name, store := range map[string]alteredInventory{
		"host read fails": {inventoryStore: original, host: func(state.Host) (state.Host, error) { return state.Host{}, failed }},
		"private address": {inventoryStore: original, host: func(h state.Host) (state.Host, error) { h.IP = "10.0.0.5"; return h, nil }},
		"root login":      {inventoryStore: original, host: func(h state.Host) (state.Host, error) { h.SSHUser = "root"; return h, nil }},
		"same host key": {inventoryStore: original, host: func(h state.Host) (state.Host, error) {
			h.HostKeyFingerprint = f.src.HostKeyFingerprint
			return h, nil
		}},
		"domain read fails": {inventoryStore: original, domains: func([]state.Domain) ([]state.Domain, error) { return nil, failed }},
		"manual DNS": {inventoryStore: original, domains: func(d []state.Domain) ([]state.Domain, error) {
			d[0].Provider = "manual"
			return d, nil
		}},
		"dashboard removed": {inventoryStore: original, domains: func(d []state.Domain) ([]state.Domain, error) {
			var kept []state.Domain
			for _, v := range d {
				if v.Name != f.dashboard {
					kept = append(kept, v)
				}
			}
			return kept, nil
		}},
		"record renamed": {inventoryStore: original, domains: func(d []state.Domain) ([]state.Domain, error) {
			for i := range d {
				if d[i].Name != f.dashboard {
					d[i].Name = "other.example.org"
				}
			}
			return d, nil
		}},
	} {
		f.e.db = store
		if _, ok := f.e.movePlan(ctx, draft, review, f.dashboard); ok {
			t.Errorf("%s: built a move plan", name)
		}
	}
	f.e.db = original

	blocked := *draft
	blocked.Blockers = append(append([]string(nil), draft.Blockers...), "destination_service_verification_required")
	if _, ok := f.e.movePlan(ctx, &blocked, review, f.dashboard); ok {
		t.Error("built a move plan with an unknown blocker")
	}
	if _, ok := f.e.movePlan(ctx, draft, review, "elsewhere.example.org"); ok {
		t.Error("built a move plan for another dashboard")
	}
	f.e.archive.slot <- struct{}{}
	if _, ok := f.e.movePlan(ctx, draft, review, f.dashboard); ok {
		t.Error("built a move plan while a vault operation was running")
	}
	<-f.e.archive.slot
	if _, err := f.e.db.(*state.Store).Put(ctx, state.Settings{Project: "renamed", BackupDirectory: "/data/backups"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.e.movePlan(ctx, draft, review, f.dashboard); ok {
		t.Error("built a move plan after the Compose project changed")
	}
}
