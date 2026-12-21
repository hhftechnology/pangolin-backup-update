package main

import (
	"context"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func TestRunRefusesUnreadableCredentialAndBusyPort(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read any credential file")
	}
	controllerEnv(t)
	token := os.Getenv("PABU_OPERATOR_TOKEN_FILE")
	if err := os.Chmod(token, 0); err != nil {
		t.Fatal(err)
	}
	if err := run(context.Background()); err == nil || !strings.Contains(err.Error(), "could not open the operator credential") {
		t.Fatalf("started with an unreadable credential: %v", err)
	}
	if err := os.Chmod(token, 0600); err != nil {
		t.Fatal(err)
	}

	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = busy.Close() }()
	t.Setenv("PABU_LISTEN", busy.Addr().String())
	if err := run(context.Background()); err == nil || !strings.Contains(err.Error(), "listen") {
		t.Fatalf("started on a port that is already in use: %v", err)
	}
}

// Startup marks backups that were still reserved when the controller stopped
// as interrupted, before any other archive setting is checked.
func TestRunSweepsInterruptedBackupsAtStartup(t *testing.T) {
	_, statePath := controllerEnv(t)
	db, err := state.Open(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.ReserveStageArchive(t.Context(), "manual", time.Now().Add(-48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	stage := t.TempDir()
	if err := os.Mkdir(stage+"/.pabu-capture-old", 0700); err != nil {
		t.Fatal(err)
	}
	// A stage directory without its other archive settings stops startup
	// after the sweep.
	t.Setenv("PABU_ARCHIVE_STAGE_DIRECTORY", stage)
	if err := run(context.Background()); err == nil {
		t.Fatal("started with an incomplete archive configuration")
	}
	db, err = state.Open(statePath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	entry, err := db.StageArchiveEntryByID(t.Context(), "manual")
	if err != nil || entry == nil || entry.Status == "reserved" {
		t.Fatalf("interrupted backup still reserved: %+v %v", entry, err)
	}
}

func TestStartReturnsExitCodes(t *testing.T) {
	var out strings.Builder
	if code := start([]string{"no-such-command"}, &out); code != 1 {
		t.Fatalf("unknown command exited %d", code)
	}
	controllerEnv(t)
	t.Setenv("PABU_PROJECT", "Not Valid")
	if code := start(nil, &out); code != 1 {
		t.Fatalf("controller with a bad project exited %d", code)
	}
	t.Setenv("PABU_PROJECT", "pangolin")
	if code := start([]string{"check-config"}, &out); code != 0 || out.Len() == 0 {
		t.Fatalf("check-config exited %d: %q", code, out.String())
	}
}
