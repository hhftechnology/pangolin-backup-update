package controller

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/notices"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
	"golang.org/x/crypto/ssh"
)

func TestManagedLifecycle(t *testing.T) {
	const origin = "http://127.0.0.1:8088"
	const token = "synthetic-operator-fixture-for-managed-lifecycle"
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "controller.sqlite")
	db, err := state.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	drafts, err := notices.OpenNotificationDrafts(file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = drafts.Close() }()
	data := filepath.Join(dir, "synthetic.sqlite")
	sqlite, err := sql.Open("sqlite", data)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sqlite.Exec("CREATE TABLE app (id int)"); err != nil {
		t.Fatal(err)
	}
	if err := sqlite.Close(); err != nil {
		t.Fatal(err)
	}
	snapshot, err := os.ReadFile(data)
	if err != nil {
		t.Fatal(err)
	}
	opts := ManagedOptions{StatePath: file, Inventory: InventoryOptions{NotificationDrafts: drafts}, backupTransport: func(ctx context.Context, b *remoteSource, cmd string, w io.Writer) error {
		switch cmd {
		case probeSQLite:
			_, err := io.WriteString(w, "ready\n")
			return err
		case snapshotSQLite:
			_, err := w.Write(snapshot)
			return err
		default:
			t.Fatal("unexpected remote command")
			return nil
		}
	}}
	var m *Managed
	restart := func() {
		if m != nil {
			m.Close()
		}
		m, err = NewManaged(t.Context(), fstest.MapFS{"index.html": {Data: []byte("fixture")}}, Overview{Project: "pangolin"}, token, origin, db, opts)
		if err != nil {
			t.Fatal(err)
		}
	}
	restart()
	defer func() {
		if m != nil {
			m.Close()
		}
	}()
	call := func(path string, input any, status int) string {
		t.Helper()
		method := "GET"
		var body []byte
		if input != nil {
			method = "POST"
			body, _ = json.Marshal(input)
		}
		if path == "staged-archive" && input != nil {
			body = nil
		}
		req := httptest.NewRequest(method, origin+"/api/v1/"+path, bytes.NewReader(body))
		req.RemoteAddr = "127.0.0.1:5555"
		req.SetBasicAuth("operator", token)
		req.Header.Set("Origin", origin)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		m.ServeHTTP(rec, req)
		if rec.Code != status {
			t.Fatalf("%s: got %d, want %d: %.240s", path, rec.Code, status, rec.Body.String())
		}
		return rec.Body.String()
	}
	for _, test := range []struct {
		address, from string
		auth          bool
		expect        int
	}{
		{"127.0.0.1:55", origin, false, 401},
		{"127.0.0.1:55", "https://other.example", true, 403},
		{"1.1.1.1:55", origin, true, 403},
		{"172.18.0.1:55", origin, true, 403},
	} {
		r := httptest.NewRequest(http.MethodPost, origin+"/api/v1/managed/recovery-key", nil)
		r.RemoteAddr = test.address
		if test.auth {
			r.SetBasicAuth("operator", token)
		}
		r.Header.Set("Origin", test.from)
		w := httptest.NewRecorder()
		m.ServeHTTP(w, r)
		if w.Code != test.expect {
			t.Fatalf("unexpected access %s %d", test.address, w.Code)
		}
	}
	old := m.revision
	call("managed/updates", workerChange{Revision: old, Action: "activate", Version: "latest"}, 400)
	call("managed/updates", workerChange{Revision: old, Action: "activate", Version: "1.2.3"}, 200)
	call("managed/updates", workerChange{Revision: old, Action: "disable"}, 409)
	if m.current.automatic == nil {
		t.Fatal("release worker missing")
	}
	call("managed/updates", workerChange{Revision: m.revision, Action: "disable"}, 200)
	saved, err := drafts.Save(notices.DraftInput{Endpoint: "https://receiver.example/fixture", PinnedIP: "1.1.1.1", Preset: "slack", SigningSecret: "synthetic-signing-material"})
	if err != nil {
		t.Fatal(err)
	}
	call("managed/notifications", workerChange{Revision: m.revision, Action: "activate", DraftRevision: saved.Revision}, 200)
	if m.current.hook == nil {
		t.Fatal("receiver missing")
	}
	restart()
	if m.current.activeRevision != saved.Revision || m.current.automatic != nil {
		t.Fatal("configuration lost after restart")
	}
	call("managed/notifications", workerChange{Revision: m.revision, Action: "disable"}, 200)
	host, err := db.PutHost(t.Context(), state.Host{Name: "Primary", Role: "source", IP: "1.1.1.1", SSHPort: 22, SSHUser: "pabu", HostKeyFingerprint: "SHA256:" + strings.Repeat("A", 43)})
	if err != nil {
		t.Fatal(err)
	}
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(private, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	key := string(pem.EncodeToMemory(block))
	var recovery struct{ Recipient, Identity string }
	raw := call("managed/recovery-key", workerChange{Revision: m.revision, Action: "generate"}, 200)
	if json.Unmarshal([]byte(raw), &recovery) != nil || recovery.Identity == "" {
		t.Fatal("missing recovery key")
	}
	change := workerChange{Revision: m.revision, Action: "activate", HostID: host.ID, HostRevision: host.Revision, PrivateKey: key, Recipient: recovery.Recipient, Time: "02:15"}
	call("managed/backups", change, 200)
	restart()
	info := call("managed", nil, 200)
	if strings.Contains(info, "PRIVATE KEY") || strings.Contains(info, recovery.Identity) || strings.Contains(info, "receiver.example") {
		t.Fatal("credential disclosure")
	}
	if m.current.schedule == nil || m.current.hook != nil {
		t.Fatal("workers not restored")
	}
	sealed, err := os.ReadFile(file + ".notification-draft.workers")
	if err != nil || bytes.Contains(sealed, []byte("PRIVATE KEY")) {
		t.Fatal("config not sealed")
	}
	call("staged-archive", struct{}{}, 200)
	if info, err := os.Stat(filepath.Join(m.paths("vault"), m.config.Backup.ID+".age")); err != nil || info.Size() == 0 {
		t.Fatal("missing encrypted archive", err)
	}
	call("managed/backups", workerChange{Revision: m.revision, Action: "disable"}, 200)
	restart()
	if m.current.schedule != nil {
		t.Fatal("disabled schedule restarted")
	}
	dst, err := db.PutHost(t.Context(), state.Host{Name: "Destination", Role: "destination", IP: "9.9.9.9", SSHPort: 22, SSHUser: "pabu", HostKeyFingerprint: "SHA256:" + strings.Repeat("B", 43)})
	if err != nil {
		t.Fatal(err)
	}
	domain, err := db.PutDomain(t.Context(), state.Domain{HostID: host.ID, Name: "dashboard.example.net", RecordType: "A", Provider: "cloudflare", ExpectedIP: host.IP, ZoneID: strings.Repeat("a", 32)})
	if err != nil {
		t.Fatal(err)
	}
	draft, err := db.SaveRehearsal(t.Context(), 0, state.RehearsalSelection{SourceID: host.ID, DestinationID: dst.ID, DestinationIPv4: dst.IP, DomainIDs: []int64{domain.ID}})
	if err != nil {
		t.Fatal(err)
	}
	call("rehearsal-draft/migration-gate/1", nil, 200)
	review := m.jobs.review
	e := inventoryEndpoints{db: db, settings: &settingsEndpoints{db: db, defaults: Overview{Project: "pangolin"}}}
	plan, valid := e.movePlan(t.Context(), &draft, review, domain.Name)
	if !valid || !plan.current(t.Context()) {
		t.Fatal("valid managed plan was not usable")
	}
	call("managed-migration/1", map[string]any{"dashboard": domain.Name, "planSha256": review.digest, "confirmation": "MOVE 9.9.9.9"}, 400)
	call("managed-migration/1", map[string]any{"dashboard": domain.Name, "planSha256": "old", "confirmation": "MOVE 9.9.9.9"}, 409)
	host.Name = "Changed"
	if _, err = db.PutHost(t.Context(), host); err != nil {
		t.Fatal(err)
	}
	if plan.current(t.Context()) {
		t.Fatal("host change did not invalidate plan")
	}
	m.jobs.reportMove(moveStatus{Revision: 1, Running: true, Stage: "Transferring"})
	if err := m.jobs.reportUpgrade(upgradeStatus{State: "running"}); err != nil {
		t.Fatal(err)
	}
	restart()
	if !strings.Contains(call("managed-migration/1", nil, 200), "interrupted") || !strings.Contains(call("updates/apply", nil, 200), "unknown") {
		t.Fatal("lost interrupted operation")
	}
	opts.Inventory.ReadOnly = true
	restart()
	call("managed/updates", workerChange{Revision: m.revision, Action: "activate", Version: "1.2.3"}, 403)
}

type fakeMoveHost struct {
	fail  string
	calls []string
}

func (f *fakeMoveHost) run(cmd string, in io.Reader, out io.Writer) error {
	f.calls = append(f.calls, cmd)
	if cmd == f.fail {
		return io.ErrUnexpectedEOF
	}
	switch cmd {
	case sourceCheck:
		_, err := io.WriteString(out, "100")
		return err
	case destinationCheck:
		_, err := io.WriteString(out, "10000000000")
		return err
	case backupSource:
		_, err := io.WriteString(out, strings.Repeat("a", 64))
		return err
	case readBackup:
		_, err := io.WriteString(out, "archive")
		return err
	case receiveBackup:
		if _, err := io.Copy(io.Discard, in); err != nil {
			return err
		}
		_, err := io.WriteString(out, strings.Repeat("a", 64))
		return err
	}
	return nil
}

type fakeMoveProvider struct {
	changes int
	fail    bool
}

func (f *fakeMoveProvider) lookup(context.Context, state.Domain, string) string { return "record" }
func (f *fakeMoveProvider) change(context.Context, state.Domain, string, string) bool {
	f.changes++
	return !f.fail
}
func TestManagedMoveFailureBoundaries(t *testing.T) {
	for _, tc := range []struct {
		fail, outcome string
		dns           int
	}{
		{sourceCheck, "unchanged", 0}, {installBackup, "restored", 0}, {startDestination, "check-destination", 0}, {"dns", "check-dns", 1}, {"", "complete", 1},
	} {
		t.Run(tc.outcome, func(t *testing.T) {
			src, dst := &fakeMoveHost{fail: tc.fail}, &fakeMoveHost{fail: tc.fail}
			dns := &fakeMoveProvider{fail: tc.fail == "dns"}
			p := movePlan{src: state.Host{IP: "1.1.1.1"}, dst: state.Host{IP: "9.9.9.9"}, records: []state.Domain{{ID: 1}}, current: func(context.Context) bool { return true }}
			var result moveStatus
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			executeMove(ctx, p, src, dst, dns, func(string) bool { return true }, func(s moveStatus) { result = s })
			if result.Running || result.Outcome != tc.outcome || dns.changes != tc.dns {
				t.Fatalf("%+v DNS changes %d", result, dns.changes)
			}
			for _, cmd := range src.calls {
				if cmd == restartSource && tc.outcome != "restored" {
					t.Fatal("restarted a potentially competing writer")
				}
			}
		})
	}
}
