//go:build linux

package rescueboot

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeDocker writes a shell script that answers the Docker CLI calls the boot
// proof makes. Each call is logged. mode selects a failure:
// create, start, unhealthy, stop, inspect, rm or ok.
func fakeDocker(t *testing.T, mode string) (bin, log string) {
	t.Helper()
	dir := t.TempDir()
	log = filepath.Join(dir, "calls.log")
	bin = filepath.Join(dir, "docker")
	script := `#!/bin/sh
shift 3
echo "$*" >> ` + log + `
mode=` + mode + `
case "$1" in
create) [ "$mode" = create ] && exit 1; exit 0 ;;
start) [ "$mode" = start ] && exit 1; exit 0 ;;
stop) [ "$mode" = stop ] && exit 1; exit 0 ;;
rm) [ "$mode" = rm ] && exit 1; exit 0 ;;
inspect)
  [ "$mode" = inspect ] && exit 1
  for last; do :; done
  echo "$last"; exit 0 ;;
exec)
  [ "$mode" = unhealthy ] && exit 1
  case "$*" in
  *initial-setup-complete*) echo '{"success":true,"data":{"complete":true}}' ;;
  *) echo '{"message":"Healthy"}' ;;
  esac
  exit 0 ;;
esac
exit 2
`
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return bin, log
}

func accountDatabase(t *testing.T, dir, id string) (string, string) {
	t.Helper()
	path := filepath.Join(dir, "db.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE "user" (id TEXT PRIMARY KEY); INSERT INTO "user" VALUES ('` + id + `')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(id))
	return path, hex.EncodeToString(sum[:])
}

func TestBootConfigWithFakeDocker(t *testing.T) {
	work := t.TempDir()
	database, account := accountDatabase(t, work, "admin-account")
	archive := strings.Repeat("a", 64)
	bin, log := fakeDocker(t, "ok")
	report, err := bootConfig(context.Background(), bin, work, filepath.Join(work, "config"), database, archive, account, Image)
	if err != nil || !report.SetupComplete || !report.AccountPresent || report.ArchiveSHA256 != archive || report.Image != Image {
		t.Fatalf("boot report %+v %v", report, err)
	}
	calls, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"create --name pabu-boot-", "start pabu-boot-", "exec pabu-boot-", "stop --time 6", "rm --force --volumes"} {
		if !strings.Contains(string(calls), want) {
			t.Errorf("docker was not asked to %q:\n%s", want, calls)
		}
	}
	if _, err := bootConfig(context.Background(), bin, work, filepath.Join(work, "config"), database, archive, strings.Repeat("b", 64), Image); err == nil {
		t.Fatal("boot accepted an unknown account")
	}
}

func TestBootConfigFailures(t *testing.T) {
	for mode, want := range map[string]string{
		"create":  "could not create",
		"start":   "could not start",
		"stop":    "could not stop",
		"inspect": "cleanup ownership",
		"rm":      "could not clean up",
	} {
		t.Run(mode, func(t *testing.T) {
			work := t.TempDir()
			database, account := accountDatabase(t, work, "admin-account")
			bin, _ := fakeDocker(t, mode)
			_, err := bootConfig(context.Background(), bin, work, filepath.Join(work, "config"), database, strings.Repeat("a", 64), account, Image)
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("got %v, want %q", err, want)
			}
		})
	}
	t.Run("never healthy", func(t *testing.T) {
		work := t.TempDir()
		database, account := accountDatabase(t, work, "admin-account")
		bin, _ := fakeDocker(t, "unhealthy")
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		defer cancel()
		_, err := bootConfig(ctx, bin, work, filepath.Join(work, "config"), database, strings.Repeat("a", 64), account, Image)
		if err == nil || !strings.Contains(err.Error(), "did not report healthy") {
			t.Fatalf("got %v", err)
		}
	})
}

func TestCappedOutput(t *testing.T) {
	var out cappedOutput
	if n, _ := out.Write([]byte("small")); n != 5 || out.overflow {
		t.Fatal("small write")
	}
	big := make([]byte, maxOutput)
	if n, _ := out.Write(big); n != len(big) || !out.overflow || len(out.data) != maxOutput {
		t.Fatalf("overflow not recorded: %d %t", len(out.data), out.overflow)
	}
}

func TestBootRefusesBeforeDocker(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("boot refuses root before checking digests")
	}
	if _, err := Run(context.Background(), strings.NewReader(""), "identity", "bad", strings.Repeat("a", 64)); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("bad archive digest: %v", err)
	}
	if _, err := rescueDocker(); err == nil {
		t.Log("a local Docker socket is present on this machine")
	}
}
