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
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"testing/synctest"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/hostcheck"
	"github.com/hhftechnology/pangolin-backup-update/internal/migration"
	"github.com/hhftechnology/pangolin-backup-update/internal/notices"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
	"golang.org/x/crypto/ssh"
)

// readyHostFacts is probe output from a VPS that meets every prerequisite.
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
		if isStackFiles(cmd) {
			return writeStackFiles(w)
		}
		switch cmd {
		case hostcheck.Command():
			_, err := io.WriteString(w, readyHostFacts)
			return err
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
	_, err = db.SaveRehearsal(t.Context(), 0, state.RehearsalSelection{SourceID: host.ID, DestinationID: dst.ID, DestinationIPv4: dst.IP, DomainIDs: []int64{domain.ID}})
	if err != nil {
		t.Fatal(err)
	}
	var gate migrationGate
	if json.Unmarshal([]byte(call("rehearsal-draft/migration-gate/1", nil, 200)), &gate) != nil ||
		gate.PlanSHA256 == "" || gate.ManagedDashboard != "" || m.jobs.review.digest != "" {
		t.Fatal("review without recovery evidence enabled a move")
	}
	call("managed-migration/1", map[string]any{"dashboard": domain.Name, "planSha256": gate.PlanSHA256, "confirmation": "MOVE 9.9.9.9"}, 409)
	call("managed-migration/1", map[string]any{"dashboard": domain.Name, "planSha256": "old", "confirmation": "MOVE 9.9.9.9"}, 409)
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
	fail string
	// exit, when set, is the exit status the failing step reports.
	exit  int
	calls []string
	// mu guards calls, fail, exit and nonce: a proof that fails closed can
	// return while its listener or source read is still running on this
	// fake, so those reads may overlap the test's own.
	mu    sync.Mutex
	nonce string
	// selected is the address the proof listener was told to count.
	selected string
	// local makes the proof listener report that only this host read it.
	local bool
	// hold keeps the proof listener open this long, as the real one stays
	// open for 20 seconds.
	hold time.Duration
	// peerOf, on a source, is the destination whose nonce its peer read
	// returns; nil means the source can't reach the destination.
	peerOf *fakeMoveHost
}

// proofSelected is the address the fake destination's listener was told to
// count outside readers on.
func (f *fakeMoveHost) proofSelected() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.selected
}

// callLog is a copy of the commands run so far.
func (f *fakeMoveHost) callLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// setFail makes cmd fail from now on, while commands may be running.
func (f *fakeMoveHost) setFail(cmd string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail = cmd
}

// proofNonce is the nonce the fake destination received over "SSH".
func (f *fakeMoveHost) proofNonce() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.nonce
}

// withProofs lets a test plan's destination answer its own proof and makes
// the source's public address go quiet once stopped.
func withProofs(p *movePlan, dst *fakeMoveHost) {
	p.answer = func(_ context.Context, ip string) string {
		if ip != p.dstIP || dst.proofNonce() == "" || dst.proofSelected() != ip {
			return ""
		}
		return "pabu-proof " + dst.proofNonce()
	}
	p.listening = func(context.Context, string) bool { return false }
}

var testAccess = moveAccess{Path: "/opt/pangolin", SSHUser: "pabu", Owner: "deploy", Group: "ops", UID: 1001, GID: 1002, Mode: "0750"}

func (f *fakeMoveHost) run(cmd string, in io.Reader, out io.Writer) error {
	f.mu.Lock()
	f.calls = append(f.calls, cmd)
	fail, exit := cmd == f.fail, f.exit
	f.mu.Unlock()
	if fail {
		if exit != 0 {
			return fakeExit(exit)
		}
		return io.ErrUnexpectedEOF
	}
	switch cmd {
	case proveServiceAddress:
		b, err := io.ReadAll(in)
		if err != nil {
			return err
		}
		// The real listener takes the selected address, then the nonce.
		words := strings.Fields(string(b))
		if len(words) != 2 {
			return io.ErrUnexpectedEOF
		}
		f.mu.Lock()
		f.selected, f.nonce = words[0], words[1]
		f.mu.Unlock()
		time.Sleep(f.hold)
		if f.local {
			_, err = io.WriteString(out, "local\n")
		} else {
			_, err = io.WriteString(out, "outside\n")
		}
		return err
	case readPeerProof:
		if f.peerOf == nil || f.peerOf.proofNonce() == "" {
			return io.ErrUnexpectedEOF
		}
		_, err := io.WriteString(out, "pabu-proof "+f.peerOf.proofNonce()+"\n")
		return err
	case readMoveAccess:
		return json.NewEncoder(out).Encode(testAccess)
	case checkMoveAccess:
		var got moveAccess
		if json.NewDecoder(in).Decode(&got) != nil || got != testAccess {
			return io.ErrUnexpectedEOF
		}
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

// fakeExit is a remote script's exit status, as ssh.ExitError reports it.
type fakeExit int

func (e fakeExit) Error() string   { return "exit status " + strconv.Itoa(int(e)) }
func (e fakeExit) ExitStatus() int { return int(e) }

type fakeMoveProvider struct {
	changes int
	fail    bool
	failAt  int
}

func (f *fakeMoveProvider) lookup(context.Context, state.Domain, string) string { return "record" }
func (f *fakeMoveProvider) change(context.Context, state.Domain, string, string) bool {
	f.changes++
	return !f.fail && f.changes != f.failAt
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
			p := movePlan{src: state.Host{IP: "1.1.1.1"}, dst: state.Host{IP: "9.9.9.9"}, srcIP: "1.1.1.1", dstIP: "9.9.9.9", records: []state.Domain{{ID: 1}}, current: func(context.Context) bool { return true }}
			p.checks.Routes = []moveRoute{{Hostname: "app.example.org"}}
			p.access, p.dst.SSHUser = testAccess, testAccess.SSHUser
			p.marker = func(context.Context, migration.StagedHTTPSCheck) error { return nil }
			withProofs(&p, dst)
			var result moveStatus
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			executeMove(ctx, p, src, dst, dns, func(string) bool { return true }, func(s moveStatus) { result = s })
			if result.Running || result.Outcome != tc.outcome || dns.changes != tc.dns {
				t.Fatalf("%+v DNS changes %d", result, dns.changes)
			}
			for _, cmd := range src.callLog() {
				if cmd == restartSource && tc.outcome != "restored" {
					t.Fatal("restarted a potentially competing writer")
				}
			}
		})
	}
}

// F12: a source the check refuses for its links says so, before anything
// stops; one it could not read in full says that instead, and a source check
// that fails another way keeps the generic stage.
func TestManagedMoveNamesRefusedSourceLinks(t *testing.T) {
	for exit, want := range map[int]string{sourceLinksRefused: sourceLinksStage, sourceLinksUnread: sourceUnreadStage, 1: "Source layout, running services and free space", 0: "Source layout, running services and free space"} {
		src, dst := &fakeMoveHost{fail: sourceCheck, exit: exit}, &fakeMoveHost{}
		p := movePlan{src: state.Host{IP: "1.1.1.1"}, dst: state.Host{IP: "9.9.9.9"}, srcIP: "1.1.1.1", dstIP: "9.9.9.9", current: func(context.Context) bool { return true }}
		var result moveStatus
		executeMove(t.Context(), p, src, dst, &fakeMoveProvider{}, func(string) bool { return true }, func(s moveStatus) { result = s })
		if result.Running || result.Outcome != "unchanged" || result.Stage != want {
			t.Errorf("exit %d: %+v, want stage %q", exit, result, want)
		}
		for _, cmd := range src.callLog() {
			if cmd == stopSource {
				t.Errorf("exit %d: stopped the source", exit)
			}
		}
		if len(dst.callLog()) != 0 {
			t.Errorf("exit %d: touched the destination: %v", exit, dst.callLog())
		}
	}
}

func TestManagedCutoverChecks(t *testing.T) {
	for _, tc := range []struct {
		fault, outcome      string
		attempted, verified int
	}{
		{"missing-proof", "unchanged", 0, 0},
		{"account-mismatch", "unchanged", 0, 0},
		{"changed-mode", "unchanged", 0, 0},
		{"restored-owner", "restored", 0, 0},
		{"proof-changed", "check-destination", 0, 0},
		{"dashboard", "check-destination", 0, 0},
		{"resource", "check-destination", 0, 0},
		{"newt", "check-destination", 0, 0},
		{"guard", "check-destination", 0, 0},
		{"source-returned", "check-writers", 0, 0},
		{"second-write", "check-dns", 2, 1},
		{"lost-route", "check-dns", 1, 1},
		{"protected", "complete", 3, 3},
		{"without-guard", "complete", 3, 3},
	} {
		t.Run(tc.fault, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				src, dst, dns := &fakeMoveHost{}, &fakeMoveHost{}, &fakeMoveProvider{}
				p := movePlan{src: state.Host{IP: "1.1.1.1"}, dst: state.Host{IP: "9.9.9.9"}, srcIP: "1.1.1.1", dstIP: "9.9.9.9", records: []state.Domain{{ID: 1}, {ID: 2}, {ID: 3}}}
				p.checks.Routes = []moveRoute{{Hostname: "app.example.org", Path: "/ready"}, {Hostname: "second.example.org", Path: "/ready"}}
				p.access, p.dst.SSHUser = testAccess, testAccess.SSHUser
				withProofs(&p, dst)
				if tc.fault != "without-guard" {
					p.checks.DenySHA256 = strings.Repeat("d", 64)
				}
				switch tc.fault {
				case "account-mismatch":
					dst.fail = checkMoveAccess
				case "changed-mode":
					p.access.Mode = "0700"
				case "restored-owner":
					dst.fail = readMoveAccess
				case "guard":
					src.fail = checkDenial
				case "newt":
					dst.fail = checkPeers
				case "second-write":
					dns.failAt = 2
				}
				started := func() bool { return slices.Contains(dst.callLog(), startDestination) }
				p.current = func(context.Context) bool {
					return tc.fault != "missing-proof" && (tc.fault != "proof-changed" || !started())
				}
				p.marker = func(_ context.Context, c migration.StagedHTTPSCheck) error {
					if c.Endpoint.Addr().String() == p.dst.IP && c.Hostname == "second.example.org" &&
						(tc.fault == "resource" || (tc.fault == "lost-route" && dns.changes == 1)) {
						return io.ErrUnexpectedEOF
					}
					return nil
				}
				var result moveStatus
				executeMove(t.Context(), p, src, dst, dns, func(ip string) bool {
					if ip == p.src.IP {
						return true
					}
					if !slices.Contains(src.callLog(), stopSource) || !slices.Contains(src.callLog(), sourceStopped) || !started() {
						t.Fatal("destination without confirmed source stop")
					}
					if tc.fault == "source-returned" {
						src.setFail(sourceStopped)
					}
					return tc.fault != "dashboard"
				}, func(s moveStatus) { result = s })
				if result.Running || result.Outcome != tc.outcome || dns.changes != tc.attempted || result.Changed != tc.verified {
					t.Fatalf("%+v attempted %d", result, dns.changes)
				}
				if slices.Contains(src.callLog(), restartSource) != (tc.outcome == "restored") ||
					(tc.outcome == "unchanged" && slices.Contains(src.callLog(), stopSource)) || (tc.outcome == "restored" && started()) {
					t.Fatal("unsafe source transition")
				}
				if tc.outcome == "complete" && slices.Contains(src.callLog(), checkDenial) != (tc.fault == "protected") {
					t.Fatal("wrong enforcement profile")
				}
			})
		})
	}
}
