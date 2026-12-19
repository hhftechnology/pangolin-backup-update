//go:build linux

package controller

import (
	"net/http"
	"os"
	"testing"
	"time"
)

func TestManualArchiveRouteRefusals(t *testing.T) {
	opts, _, _ := stageArchiveBase(t)
	h, e := inventoryFixture(t, InventoryOptions{StageArchive: opts})
	req := func(method, path string) int {
		return inventoryRequest(t, h, method, path, nil, inventoryOrigin, true).Code
	}
	if code := req(http.MethodPost, "/staged-archives/never-made/acknowledge"); code != http.StatusConflict {
		t.Errorf("acknowledging an unknown attempt answered %d", code)
	}
	if err := e.archive.db.ReserveScopedStageArchive(t.Context(), opts.ID, time.Now(), e.archive.scope); err != nil {
		t.Fatal(err)
	}
	if code := req(http.MethodPost, "/staged-archive"); code != http.StatusConflict {
		t.Errorf("capturing over an existing attempt answered %d", code)
	}
	if code := req(http.MethodPost, "/staged-archive/allocate"); code != http.StatusConflict {
		t.Errorf("allocating while the attempt is unreviewed answered %d", code)
	}
	if err := os.Chmod(opts.VaultDirectory, 0755); err != nil {
		t.Fatal(err)
	}
	if code := req(http.MethodPost, "/staged-archive"); code != http.StatusServiceUnavailable {
		t.Errorf("capturing into a shared vault answered %d", code)
	}
	if err := os.Chmod(opts.VaultDirectory, 0700); err != nil {
		t.Fatal(err)
	}
	e.archive.config.ID = ""
	for _, path := range []string{"/staged-archive", "/staged-archive/allocate", "/staged-archives/manual/acknowledge"} {
		if code := req(http.MethodPost, path); code != http.StatusNotFound {
			t.Errorf("%s without manual archives answered %d", path, code)
		}
	}
}
