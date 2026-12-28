//go:build unix

package hostops

import (
	"bytes"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
	"github.com/hhftechnology/pangolin-backup-update/internal/hostcheck"
	_ "modernc.org/sqlite"
)

// streamStackFiles runs the stack-files script on stack and unpacks its
// stream the way a managed backup does.
func streamStackFiles(t *testing.T, stack string) (string, error) {
	t.Helper()
	argv, err := Command("stack-files", stack)
	if err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("stack files: %v\n%s", err, stderr.String())
	}
	stage := filepath.Join(t.TempDir(), "stage")
	if err := os.Mkdir(stage, 0o700); err != nil {
		t.Fatal(err)
	}
	return stage, backup.ExtractStackFiles(t.Context(), &out, stage, 1<<20, 999)
}

func writeStack(t *testing.T) string {
	t.Helper()
	stack := filepath.Join(t.TempDir(), "pangolin")
	for name, body := range map[string]string{"docker-compose.yml": "services: {}\n", "config/config.yml": "app: {}\n", "config/db/db.sqlite": "live"} {
		p := filepath.Join(stack, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return stack
}

// CrowdSec keeps writing its database during a backup. The stream carries a
// consistent copy of it, taken with the online backup API, and never the live
// file with sidecars read at another moment.
func TestStackFilesSnapshotCrowdSecDatabase(t *testing.T) {
	for _, tool := range []string{"sh", "python3", "tar"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " unavailable")
		}
	}
	if out, err := exec.Command("tar", "--version").Output(); err != nil || !strings.Contains(string(out), "GNU tar") {
		t.Skip("tar is not GNU tar")
	}
	stack := writeStack(t)
	if !hostcheck.ValidStackPath(stack) {
		t.Skip("temporary folders are not plain paths")
	}
	live := filepath.Join(stack, "config/crowdsec/db/crowdsec.db")
	if err := os.MkdirAll(filepath.Dir(live), 0o700); err != nil {
		t.Fatal(err)
	}
	// A running CrowdSec: its writes sit in the WAL, not yet in the file.
	db, err := sql.Open("sqlite", live)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	db.SetMaxOpenConns(1)
	for _, q := range []string{"PRAGMA journal_mode=WAL", "PRAGMA wal_autocheckpoint=0", "CREATE TABLE decisions(value TEXT)", "INSERT INTO decisions VALUES ('ban 192.0.2.1')"} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(live + "-wal"); err != nil {
		t.Fatalf("the fixture has no WAL: %v", err)
	}
	stage, err := streamStackFiles(t, stack)
	if err != nil {
		t.Fatal(err)
	}
	for _, sidecar := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(filepath.Join(stage, "config/crowdsec/db/crowdsec.db"+sidecar)); !os.IsNotExist(err) {
			t.Errorf("stream carried the live %s: %v", sidecar, err)
		}
	}
	copied, err := sql.Open("sqlite", filepath.Join(stage, "config/crowdsec/db/crowdsec.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := copied.Close(); err != nil {
			t.Error(err)
		}
	})
	var value string
	if err := copied.QueryRow("SELECT value FROM decisions").Scan(&value); err != nil || value != "ban 192.0.2.1" {
		t.Fatalf("copied database: %q %v", value, err)
	}
	if _, err := os.Stat(filepath.Join(stage, "config/db")); !os.IsNotExist(err) {
		t.Fatalf("stream carried Pangolin's live database: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(os.TempDir(), "tmp.*", "db")); len(left) != 0 {
		t.Errorf("snapshot left behind: %v", left)
	}
}

// A file the online backup can't read fails the stream instead of sending
// the live file, and a stack without CrowdSec streams as before.
func TestStackFilesCrowdSecFailuresAndAbsence(t *testing.T) {
	for _, tool := range []string{"sh", "python3", "tar"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " unavailable")
		}
	}
	if out, err := exec.Command("tar", "--version").Output(); err != nil || !strings.Contains(string(out), "GNU tar") {
		t.Skip("tar is not GNU tar")
	}
	plain := writeStack(t)
	if !hostcheck.ValidStackPath(plain) {
		t.Skip("temporary folders are not plain paths")
	}
	if _, err := streamStackFiles(t, plain); err != nil {
		t.Fatalf("stack without CrowdSec: %v", err)
	}
	broken := writeStack(t)
	live := filepath.Join(broken, "config/crowdsec/db/crowdsec.db")
	if err := os.MkdirAll(filepath.Dir(live), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(live, []byte("not a database"), 0o600); err != nil {
		t.Fatal(err)
	}
	argv, err := Command("stack-files", broken)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(argv[0], argv[1:]...).Output(); err == nil || len(out) != 0 {
		t.Fatalf("a database that can't be copied streamed: %d bytes, %v", len(out), err)
	}
}
