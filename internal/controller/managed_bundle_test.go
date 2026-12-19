package controller

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func TestStackFilesCommandUsesTheSavedFolder(t *testing.T) {
	b := &remoteSource{}
	if got := b.stackFilesCommand(); !strings.HasPrefix(got, "sh -c 'cd /opt/pangolin && ") || !isStackFiles(got) {
		t.Fatalf("default %q", got)
	}
	b.Host.StackPath, b.Sudo = "/srv/pangolin", true
	if got := b.stackFilesCommand(); !strings.HasPrefix(got, "sudo -n sh -c 'cd /srv/pangolin && ") {
		t.Fatalf("saved folder %q", got)
	}
	b.Host.StackPath = "/srv/x;id"
	if got := b.stackFilesCommand(); !strings.Contains(got, "cd /opt/pangolin && ") {
		t.Fatalf("invalid folder reached the command: %q", got)
	}
}

func TestManagedCaptureIsAFullRecoveryBundle(t *testing.T) {
	f := newManagedFixture(t, nil)
	host, err := f.db.PutHost(t.Context(), state.Host{Name: "Primary", Role: "source", IP: "1.1.1.1", SSHPort: 22, SSHUser: "pabu", HostKeyFingerprint: "SHA256:" + strings.Repeat("A", 43)})
	if err != nil {
		t.Fatal(err)
	}
	snapshot := sqliteFixtureBytes(t)
	stackErr := error(nil)
	b := &remoteSource{Host: host, transport: func(_ context.Context, _ *remoteSource, cmd string, w io.Writer) error {
		switch {
		case isStackFiles(cmd):
			if stackErr != nil {
				return stackErr
			}
			return writeStackFiles(w)
		case strings.Contains(cmd, "os_id"):
			_, err := io.WriteString(w, readyHostFacts)
			return err
		case cmd == snapshotSQLite:
			_, err := w.Write(snapshot)
			return err
		}
		return errors.New("unexpected command")
	}}
	stage := filepath.Join(t.TempDir(), "stage")
	if err := b.capture(t.Context(), f.db, f.m.jobs, stage, 1<<20); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"docker-compose.yml", "config/config.yml", "config/db/db.sqlite"} {
		if _, err := os.Stat(filepath.Join(stage, name)); err != nil {
			t.Fatalf("bundle lacks %s: %v", name, err)
		}
	}
	stackErr = errors.New("tar failed")
	if err := b.capture(t.Context(), f.db, f.m.jobs, filepath.Join(t.TempDir(), "stage"), 1<<20); !errors.Is(err, backup.ErrStackFiles) {
		t.Fatalf("failed stack stream: %v", err)
	}
	stackErr = nil
	if err := b.capture(t.Context(), f.db, f.m.jobs, filepath.Join(t.TempDir(), "stage"), int64(len(snapshot))); err == nil {
		t.Fatal("a database that fills the budget left room for stack files")
	}
}

func TestSourceKindNamesTheVPSStackBackup(t *testing.T) {
	for want, opts := range map[string]StageArchiveOptions{
		"pangolin-vps":    {remote: &remoteSource{}, SQLiteSourceDirectory: "/s"},
		"pangolin-bundle": {StackStageDirectory: "/b", SQLiteSourceDirectory: "/s"},
		"pangolin-sqlite": {SQLiteSourceDirectory: "/s"},
		"staged":          {},
	} {
		if got := (&stagedArchiveEndpoints{config: opts}).sourceKind(); got != want {
			t.Errorf("%s: got %s", want, got)
		}
	}
}
