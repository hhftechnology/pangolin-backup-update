//go:build linux

package controller

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/rescueproof"
)

func readGate(t *testing.T, f migrationFlow, status int) migrationGate {
	t.Helper()
	rec := inventoryRequest(t, f.h, "GET", "/rehearsal-draft/migration-gate/1", nil, inventoryOrigin, true)
	if status != 200 {
		assertStatus(t, rec, status)
		return migrationGate{}
	}
	return assertDecoded[migrationGate](t, rec, 200)
}

// The gate rechecks the attached recovery evidence each time. Any change to
// the vault copy, the enrolled profile or the managed route checks takes the
// move back out of review.
func TestMigrationGateRechecksRecoveryEvidence(t *testing.T) {
	f := newMigrationFlow(t)
	if gate := readGate(t, f, 200); gate.Recovery != "isolated-only" || gate.ManagedDashboard == "" {
		t.Fatalf("fixture gate did not admit the move: %+v", gate)
	}

	f.e.archive.slot <- struct{}{}
	readGate(t, f, 409)
	<-f.e.archive.slot

	checks := f.e.moveChecksJSON
	f.e.moveChecksJSON = `{"dashboard":"other.example.org"}`
	if gate := readGate(t, f, 200); !slices.Contains(gate.Blockers, "managed_route_checks_required") || gate.ManagedDashboard != "" {
		t.Fatalf("gate accepted route checks for another dashboard: %+v", gate)
	}
	f.e.moveChecksJSON = checks

	profile := f.e.archive.config.RecoveryProfile
	f.e.archive.config.RecoveryProfile = rescueproof.Profile
	if gate := readGate(t, f, 200); gate.Recovery != "not-current" {
		t.Fatalf("gate accepted evidence from another recovery profile: %+v", gate)
	}
	f.e.archive.config.RecoveryProfile = profile

	vault := filepath.Join(f.e.archive.config.VaultDirectory, f.e.archive.config.ID+".age")
	original, err := os.ReadFile(vault)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(vault, []byte("a different encrypted file"), 0600); err != nil {
		t.Fatal(err)
	}
	if gate := readGate(t, f, 200); gate.Recovery != "not-current" || gate.ArchiveSHA256 != "" {
		t.Fatalf("gate accepted a vault copy that no longer matches: %+v", gate)
	}
	if err := os.WriteFile(vault, original, 0600); err != nil {
		t.Fatal(err)
	}

	quarantine := filepath.Join(f.e.archive.config.VaultDirectory, quarantineDir)
	if err := os.Mkdir(quarantine, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(quarantine, f.e.archive.config.ID+".age"), original, 0600); err != nil {
		t.Fatal(err)
	}
	if gate := readGate(t, f, 200); gate.Recovery != "not-current" {
		t.Fatalf("gate accepted a copy that is also in quarantine: %+v", gate)
	}
}
