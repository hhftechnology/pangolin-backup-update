//go:build linux

package controller

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestArchiveStatusAndLedgerEdges(t *testing.T) {
	f := newQuarantineFixture(t, func(o *StageArchiveOptions) { o.LedgerExport = "1" }, []string{"keeper"}, map[string]bool{"keeper": true})
	ledger := filepath.Join(f.opts.VaultDirectory, "ledger-latest.json.age")
	f.e.archive.exportLedgerSnapshot(t.Context())
	if _, err := os.Stat(ledger); err != nil {
		t.Fatalf("ledger snapshot not written: %v", err)
	}
	if err := os.Remove(ledger); err != nil {
		t.Fatal(err)
	}
	// Without its stage directory the snapshot is skipped, not half-written.
	stage := f.e.archive.config.StageDirectory
	f.e.archive.config.StageDirectory = filepath.Join(stage, "absent")
	f.e.archive.exportLedgerSnapshot(t.Context())
	if _, err := os.Stat(ledger); !os.IsNotExist(err) {
		t.Fatalf("wrote a ledger without a stage directory: %v", err)
	}
	f.e.archive.config.StageDirectory = stage

	if err := os.Mkdir(filepath.Join(f.opts.VaultDirectory, quarantineDir), 0755); err != nil {
		t.Fatal(err)
	}
	assertStatus(t, inventoryRequest(t, f.h, http.MethodGet, "/staged-archive", nil, "", true), http.StatusServiceUnavailable)
}
