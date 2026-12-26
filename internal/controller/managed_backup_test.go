package controller

import (
	"archive/tar"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
	"github.com/hhftechnology/pangolin-backup-update/internal/hostcheck"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func TestRemoteSourceRunsOverPinnedSSH(t *testing.T) {
	server := newFakeSSH(t, func(cmd string, _ io.Reader, out io.Writer) uint32 {
		if cmd == "echo hi" {
			_, _ = io.WriteString(out, "hi\n")
			return 0
		}
		return 1
	})
	host := state.Host{IP: server.addr.Addr().String(), SSHPort: server.addr.Port(), SSHUser: "pabu", HostKeyFingerprint: server.fingerprint}
	b := &remoteSource{Host: host, PrivateKey: server.clientPEM}
	var out strings.Builder
	if err := b.run(t.Context(), "echo hi", &out); err != nil || out.String() != "hi\n" {
		t.Fatalf("run: %q %v", out.String(), err)
	}
	if err := b.run(t.Context(), "false", io.Discard); err == nil {
		t.Fatal("failed command reported success")
	}
	wrongKey := *b
	wrongKey.Host.HostKeyFingerprint = "SHA256:other"
	if err := wrongKey.run(t.Context(), "echo hi", io.Discard); err == nil {
		t.Fatal("changed host key accepted")
	}
	badKey := *b
	badKey.PrivateKey = "not a key"
	if err := badKey.run(t.Context(), "echo hi", io.Discard); err == nil {
		t.Fatal("unparseable key accepted")
	}
	closed := *b
	closed.Host.SSHPort = 1
	if err := closed.run(t.Context(), "echo hi", io.Discard); err == nil {
		t.Fatal("closed port reported success")
	}
	if b.python(probeSQLite) != probeSQLite {
		t.Fatal("python wrapped without sudo")
	}
	b.Sudo = true
	if b.python(probeSQLite) != "sudo -n "+probeSQLite {
		t.Fatal("python not wrapped in sudo")
	}
	b.Host.StackPath = "/srv/pangolin"
	for _, script := range []string{probeSQLite, snapshotSQLite} {
		if got := b.python(script); !strings.Contains(got, "p='/srv/pangolin/config/db/db.sqlite'") || strings.Contains(got, "/opt/pangolin") {
			t.Fatalf("saved stack folder not used: %s", got)
		}
	}
	b.Host.StackPath = "/srv/x'y"
	if b.python(probeSQLite) != "sudo -n "+probeSQLite {
		t.Fatal("an invalid folder reached the script")
	}
}

func sqliteFixtureBytes(t *testing.T) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), "db.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE app (id int); INSERT INTO app VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// isStackFiles matches the command that streams the stack's Compose and
// config files, and writeStackFiles answers it like a small stack.
func isStackFiles(cmd string) bool { return strings.Contains(cmd, "tar -cf - --exclude=config/db") }

func writeStackFiles(w io.Writer) error {
	tw := tar.NewWriter(w)
	for _, e := range []struct{ name, body string }{{"docker-compose.yml", "services: {}\n"}, {"config/", ""}, {"config/config.yml", "app: {}\n"}} {
		h := &tar.Header{Name: e.name, Mode: 0o600, Size: int64(len(e.body)), Typeflag: tar.TypeReg}
		if strings.HasSuffix(e.name, "/") {
			h.Typeflag, h.Mode = tar.TypeDir, 0o700
		}
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
		if _, err := io.WriteString(tw, e.body); err != nil {
			return err
		}
	}
	return tw.Close()
}

func TestRemoteSourceCapture(t *testing.T) {
	f := newManagedFixture(t, nil)
	host, err := f.db.PutHost(t.Context(), state.Host{Name: "Primary", Role: "source", IP: "1.1.1.1", SSHPort: 22, SSHUser: "pabu", HostKeyFingerprint: "SHA256:" + strings.Repeat("A", 43)})
	if err != nil {
		t.Fatal(err)
	}
	snapshot := sqliteFixtureBytes(t)
	reply := snapshot
	b := &remoteSource{Host: host, transport: func(_ context.Context, _ *remoteSource, cmd string, w io.Writer) error {
		if cmd == hostcheck.Command() {
			_, err := io.WriteString(w, readyHostFacts)
			return err
		}
		if isStackFiles(cmd) {
			return writeStackFiles(w)
		}
		if cmd != snapshotSQLite {
			return errors.New("unexpected command")
		}
		_, err := w.Write(reply)
		return err
	}}
	stage := filepath.Join(t.TempDir(), "stage")
	if err := b.capture(t.Context(), f.db, f.m.jobs, stage, 1<<20); err != nil {
		t.Fatalf("capture: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(stage, "config", "db", "db.sqlite")); err != nil || len(data) != len(snapshot) {
		t.Fatalf("snapshot not staged: %v", err)
	}
	if err := b.capture(t.Context(), f.db, f.m.jobs, stage, 1<<20); err == nil {
		t.Fatal("capture replaced an existing snapshot")
	}
	if err := b.capture(t.Context(), f.db, f.m.jobs, filepath.Join(t.TempDir(), "small"), 16); err == nil {
		t.Fatal("snapshot over the limit accepted")
	}
	reply = []byte(strings.Repeat("x", 200))
	if err := b.capture(t.Context(), f.db, f.m.jobs, filepath.Join(t.TempDir(), "bad"), 1<<20); err == nil {
		t.Fatal("non-SQLite snapshot accepted")
	}
	changed := *b
	changed.Host.SSHUser = "other"
	if err := changed.capture(t.Context(), f.db, f.m.jobs, filepath.Join(t.TempDir(), "changed"), 1<<20); err == nil || !strings.Contains(err.Error(), "enrollment changed") {
		t.Fatalf("changed host: %v", err)
	}
	release, ok := beginHostOperation()
	if !ok {
		t.Fatal("host operation already running")
	}
	err = b.capture(t.Context(), f.db, f.m.jobs, filepath.Join(t.TempDir(), "busy"), 1<<20)
	release()
	if err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("capture during another operation: %v", err)
	}
}

func TestCaptureRechecksAccessBeforeWriting(t *testing.T) {
	f := newManagedFixture(t, nil)
	host, err := f.db.PutHost(t.Context(), state.Host{Name: "Source", Role: "source", IP: "1.1.1.1", SSHPort: 22, SSHUser: "pabu", HostKeyFingerprint: "SHA256:" + strings.Repeat("A", 43)})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ before, after, want string }{
		{"python=3.11", "python=missing", "Python"},
		{"db=readable", "db=sudo", "Database access changed"},
		{"done=1", "", "did not finish"},
	} {
		b := &remoteSource{Host: host, transport: func(_ context.Context, _ *remoteSource, cmd string, w io.Writer) error {
			if cmd != hostcheck.Command() {
				t.Fatal("ran snapshot despite missing prerequisites")
			}
			_, err := io.WriteString(w, strings.Replace(readyHostFacts, tc.before, tc.after, 1))
			return err
		}}
		stage := filepath.Join(t.TempDir(), "snapshot")
		if err := b.capture(t.Context(), f.db, f.m.jobs, stage, 1<<20); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("wanted %q, got %v", tc.want, err)
		}
		if _, err := os.Stat(stage); !os.IsNotExist(err) {
			t.Fatal("created snapshot directory")
		}
		rec := f.m.jobs.check(host.ID)
		if rec == nil || rec.Failed != (tc.after == "") || rec.Result.Features[hostcheck.Backups].Ready {
			t.Fatal("prerequisite failure missing on dashboard")
		}
	}
	// A source enrolled through the helper stops when the helper is gone,
	// instead of calling it during the capture.
	b := &remoteSource{Host: host, Helper: true, transport: func(_ context.Context, _ *remoteSource, cmd string, w io.Writer) error {
		if cmd != hostcheck.Command() {
			t.Fatal("called the helper after it was removed")
		}
		_, err := io.WriteString(w, readyHostFacts)
		return err
	}}
	if err := b.capture(t.Context(), f.db, f.m.jobs, filepath.Join(t.TempDir(), "helper"), 1<<20); err == nil || !strings.Contains(err.Error(), "Database access changed") {
		t.Fatalf("removed helper: %v", err)
	}
}

func TestBackupActivationChecks(t *testing.T) {
	readable := true
	f := newManagedFixture(t, func(o *ManagedOptions) {
		o.backupTransport = func(_ context.Context, b *remoteSource, cmd string, w io.Writer) error {
			if isStackFiles(cmd) {
				return writeStackFiles(w)
			}
			switch cmd {
			case hostcheck.Command():
				if b.PrivateKey == "" {
					return errors.New("no key")
				}
				_, err := io.WriteString(w, readyHostFacts)
				return err
			case probeSQLite:
				if !readable {
					return errors.New("cannot open")
				}
				_, err := io.WriteString(w, "ready\n")
				return err
			}
			return errors.New("unexpected command")
		}
	})
	ctx := t.Context()
	pin := "SHA256:" + strings.Repeat("A", 43)
	source, err := f.db.PutHost(ctx, state.Host{Name: "Primary", Role: "source", IP: "1.1.1.1", SSHPort: 22, SSHUser: "pabu", HostKeyFingerprint: pin})
	if err != nil {
		t.Fatal(err)
	}
	private, err := f.db.PutHost(ctx, state.Host{Name: "Lab", Role: "source", IP: "10.0.0.5", SSHPort: 22, SSHUser: "pabu", HostKeyFingerprint: "SHA256:" + strings.Repeat("B", 43)})
	if err != nil {
		t.Fatal(err)
	}
	destination, err := f.db.PutHost(ctx, state.Host{Name: "Next", Role: "destination", IP: "9.9.9.9", SSHPort: 22, SSHUser: "pabu", HostKeyFingerprint: "SHA256:" + strings.Repeat("C", 43)})
	if err != nil {
		t.Fatal(err)
	}
	server := newFakeSSH(t, probeAnswer(readyHostFacts))
	var recovery struct{ Recipient string }
	if err := json.Unmarshal([]byte(f.call("POST", "managed/recovery-key", workerChange{Revision: f.m.revision, Action: "generate"}, 200)), &recovery); err != nil {
		t.Fatal(err)
	}
	good := workerChange{HostID: source.ID, HostRevision: source.Revision, PrivateKey: server.clientPEM, Recipient: recovery.Recipient}
	for name, c := range map[string]struct {
		change func(*workerChange)
		want   string
	}{
		"missing host":     {func(w *workerChange) { w.HostID = 999 }, "current source VPS"},
		"stale revision":   {func(w *workerChange) { w.HostRevision++ }, "current source VPS"},
		"private address":  {func(w *workerChange) { w.HostID, w.HostRevision = private.ID, private.Revision }, "PABU_SSH_ENROLLMENTS"},
		"destination role": {func(w *workerChange) { w.HostID, w.HostRevision = destination.ID, destination.Revision }, "current source VPS"},
		"bad recipient":    {func(w *workerChange) { w.Recipient = "age1nope" }, "hybrid age recipient"},
		"bad time":         {func(w *workerChange) { w.Time = "25:00" }, "valid daily time"},
		"no key":           {func(w *workerChange) { w.PrivateKey = "" }, "SSH private key"},
	} {
		in := good
		c.change(&in)
		if _, err := f.m.checkSource(ctx, in); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %q", name, err, c.want)
		}
	}
	readable = false
	if _, err := f.m.checkSource(ctx, good); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("unreadable database: %v", err)
	}
	readable = true
	zoned := good
	zoned.Time, zoned.Timezone = "02:15", "Asia/Kolkata"
	b, err := f.m.checkSource(ctx, zoned)
	if err != nil || b.Timezone != "Asia/Kolkata" || b.zone() != "Asia/Kolkata" || b.scopeID() == "" {
		t.Fatalf("zoned source: %+v %v", b, err)
	}
	utc, err := f.m.checkSource(ctx, good)
	if err != nil || utc.Timezone != "" || utc.zone() != "UTC" || utc.scopeID() != b.scopeID() {
		t.Fatalf("plain source: %+v %v", utc, err)
	}
}

// writeCrowdSecStackFiles answers the stack files command like a stack with
// CrowdSec's stock layout, plus one extra link.
func writeCrowdSecStackFiles(w io.Writer, extraAt, extraTarget string) error {
	tw := tar.NewWriter(w)
	type item struct{ name, body, link string }
	items := []item{
		{name: "docker-compose.yml", body: "services: {}\n"}, {name: "config/"}, {name: "config/config.yml", body: "app: {}\n"},
		{name: "config/crowdsec/"}, {name: "config/crowdsec/hub/"}, {name: "config/crowdsec/hub/a.yaml", body: "parser\n"},
		{name: "config/crowdsec/a.yaml", link: "/etc/crowdsec/hub/a.yaml"},
		{name: "config/crowdsec/db/"}, {name: "config/crowdsec/db/GeoLite2-City.mmdb", link: "/staging/var/lib/crowdsec/data/GeoLite2-City.mmdb"},
	}
	if extraAt != "" {
		items = append(items, item{name: extraAt, link: extraTarget})
	}
	for _, e := range items {
		h := &tar.Header{Name: e.name, Mode: 0o600, Size: int64(len(e.body)), Typeflag: tar.TypeReg}
		switch {
		case strings.HasSuffix(e.name, "/"):
			h.Typeflag, h.Mode = tar.TypeDir, 0o700
		case e.link != "":
			h.Typeflag, h.Linkname, h.Mode = tar.TypeSymlink, e.link, 0o777
		}
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
		if _, err := io.WriteString(tw, e.body); err != nil {
			return err
		}
	}
	return tw.Close()
}

// F12: a backup of a stock CrowdSec stack keeps CrowdSec's links and seals
// them as a version 2 bundle. Any other link stops the backup with
// stack_files before anything is written.
func TestRemoteCaptureKeepsCrowdSecLinks(t *testing.T) {
	f := newManagedFixture(t, nil)
	host, err := f.db.PutHost(t.Context(), state.Host{Name: "Primary", Role: "source", IP: "1.1.1.1", SSHPort: 22, SSHUser: "pabu", HostKeyFingerprint: "SHA256:" + strings.Repeat("A", 43)})
	if err != nil {
		t.Fatal(err)
	}
	snapshot := sqliteFixtureBytes(t)
	source := func(extraAt, extraTarget string) *remoteSource {
		return &remoteSource{Host: host, transport: func(_ context.Context, _ *remoteSource, cmd string, w io.Writer) error {
			switch {
			case cmd == hostcheck.Command():
				_, err := io.WriteString(w, readyHostFacts)
				return err
			case isStackFiles(cmd):
				return writeCrowdSecStackFiles(w, extraAt, extraTarget)
			case cmd == snapshotSQLite:
				_, err := w.Write(snapshot)
				return err
			}
			return errors.New("unexpected command")
		}}
	}
	stage := filepath.Join(t.TempDir(), "stage")
	if err := source("", "").capture(t.Context(), f.db, f.m.jobs, stage, 1<<20); err != nil {
		t.Fatalf("capture: %v", err)
	}
	if got, err := os.Readlink(filepath.Join(stage, "config/crowdsec/a.yaml")); err != nil || got != "/etc/crowdsec/hub/a.yaml" {
		t.Fatalf("hub link %q %v", got, err)
	}
	m, err := backup.Create(io.Discard, stage, backup.DefaultLimits())
	if err != nil || m.Version != backup.ManifestVersionLinks {
		t.Fatalf("sealed %d: %v", m.Version, err)
	}
	err = source("config/crowdsec/passwd", "/etc/passwd").capture(t.Context(), f.db, f.m.jobs, filepath.Join(t.TempDir(), "bad"), 1<<20)
	if failure := classifyCapture(err); !errors.Is(err, backup.ErrUnsupportedLink) || failure.Reason != "stack_files" || !strings.Contains(failure.Message, "link") {
		t.Fatalf("outside link: %v %+v", err, failure)
	}
}
