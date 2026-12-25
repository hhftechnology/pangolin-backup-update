package controller

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"filippo.io/age"
	"github.com/hhftechnology/pangolin-backup-update/internal/hostcheck"
	"github.com/hhftechnology/pangolin-backup-update/internal/notices"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
	"github.com/hhftechnology/pangolin-backup-update/internal/upstream"
	"golang.org/x/crypto/ssh"
)

// readyHostFacts is a probe answer from a host that has everything installed.
const readyHostFacts = "os_id=debian\nos_version=12\nuid=1000\nsudo=ok\nsudo_sqlite=ok\npython=3.11\npython_sqlite=ok\ndocker=ok\ncompose=ok\nbash=ok\ntools=ok\nmove_python=ok\nmove_docker=ok\nports=free\nstage=free\nsource=free\ngnu_tar=ok\nss=ok\nstack=present\ncompose_file=ok\ndb=readable\nstack_write=ok\nconfig_links=no\nconfig_bytes=1048576\nstack_bytes=2097152\nopt_free=21474836480\ndone=1\n"

const fixtureOrigin = "http://127.0.0.1:8088"
const fixtureToken = "synthetic-operator-fixture-for-managed-operations"

type managedFixture struct {
	t     *testing.T
	m     *Managed
	db    *state.Store
	file  string
	opts  ManagedOptions
	drafs *notices.NotificationDrafts
}

func newManagedFixture(t *testing.T, mutate func(*ManagedOptions)) *managedFixture {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "controller.sqlite")
	db, err := state.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	drafts, err := notices.OpenNotificationDrafts(file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = drafts.Close() })
	f := &managedFixture{t: t, db: db, file: file, drafs: drafts}
	f.opts = ManagedOptions{StatePath: file, Inventory: InventoryOptions{NotificationDrafts: drafts}}
	if mutate != nil {
		mutate(&f.opts)
	}
	f.restart()
	t.Cleanup(func() { f.m.Close() })
	return f
}

func (f *managedFixture) restart() {
	f.t.Helper()
	if f.m != nil {
		f.m.Close()
	}
	m, err := NewManaged(f.t.Context(), fstest.MapFS{"index.html": {Data: []byte("fixture")}}, Overview{Project: "pangolin"}, fixtureToken, fixtureOrigin, f.db, f.opts)
	if err != nil {
		f.t.Fatal(err)
	}
	f.m = m
}

func (f *managedFixture) do(method, path string, input any) *httptest.ResponseRecorder {
	f.t.Helper()
	var body []byte
	if input != nil {
		body, _ = json.Marshal(input)
	}
	req := httptest.NewRequest(method, fixtureOrigin+"/api/v1/"+path, bytes.NewReader(body))
	req.RemoteAddr = "127.0.0.1:5555"
	req.SetBasicAuth("operator", fixtureToken)
	req.Header.Set("Origin", fixtureOrigin)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	f.m.ServeHTTP(rec, req)
	return rec
}

func (f *managedFixture) call(method, path string, input any, status int) string {
	f.t.Helper()
	rec := f.do(method, path, input)
	if rec.Code != status {
		f.t.Fatalf("%s %s: got %d, want %d: %.300s", method, path, rec.Code, status, rec.Body.String())
	}
	return rec.Body.String()
}

func probeAnswer(facts string) func(string, io.Reader, io.Writer) uint32 {
	return func(cmd string, _ io.Reader, out io.Writer) uint32 {
		if cmd == hostcheck.Command() {
			_, _ = io.WriteString(out, facts)
			return 0
		}
		return 1
	}
}

// redirectDial sends every pinned dial to the fake server, keeping the saved
// host's public address in the inventory.
func redirectDial(t *testing.T, server *fakeSSH) {
	t.Helper()
	previous := dialPinned
	dialPinned = func(ctx context.Context, h state.Host, signer ssh.Signer) (*ssh.Client, error) {
		h.IP, h.SSHPort = server.addr.Addr().String(), server.addr.Port()
		return previous(ctx, h, signer)
	}
	t.Cleanup(func() { dialPinned = previous })
}

func TestHostPrerequisiteEndpoint(t *testing.T) {
	server := newFakeSSH(t, probeAnswer(readyHostFacts))
	redirectDial(t, server)
	var snapshot []byte
	f := newManagedFixture(t, func(o *ManagedOptions) {
		o.backupTransport = func(_ context.Context, _ *remoteSource, cmd string, w io.Writer) error {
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
			}
			return errors.New("unexpected command")
		}
	})
	host, err := f.db.PutHost(t.Context(), state.Host{Name: "Primary", Role: "source", IP: "1.1.1.1", SSHPort: 22, SSHUser: "pabu", HostKeyFingerprint: server.fingerprint})
	if err != nil {
		t.Fatal(err)
	}
	path := "hosts/" + itoa(host.ID) + "/prerequisites"
	f.call("POST", path, map[string]any{"revision": host.Revision}, 400)
	f.call("POST", path, map[string]any{"revision": host.Revision, "privateKey": "not a key"}, 400)
	f.call("POST", path, map[string]any{"revision": host.Revision + 1, "privateKey": server.clientPEM}, 409)
	f.call("POST", "hosts/999/prerequisites", map[string]any{"revision": 1, "privateKey": server.clientPEM}, 404)
	out := f.call("POST", path, map[string]any{"revision": host.Revision, "privateKey": server.clientPEM}, 200)
	var view hostCheckView
	if json.Unmarshal([]byte(out), &view) != nil || !view.Current || view.HostName != "Primary" || !view.Result.Features[hostcheck.Backups].Ready {
		t.Fatalf("unexpected report %s", out)
	}
	if strings.Contains(out, "PRIVATE KEY") {
		t.Fatal("key echoed")
	}
	list := f.call("GET", "host-checks", nil, 200)
	if !strings.Contains(list, `"hostName":"Primary"`) {
		t.Fatalf("list %s", list)
	}
	health := f.call("GET", "health", nil, 200)
	if !strings.Contains(health, `"hostChecks"`) || !strings.Contains(health, `"operations"`) {
		t.Fatalf("health %s", health)
	}

	// The backup source's stored key is reused when no key is supplied.
	var recovery struct{ Recipient, Identity string }
	if json.Unmarshal([]byte(f.call("POST", "managed/recovery-key", workerChange{Revision: f.m.revision, Action: "generate"}, 200)), &recovery) != nil {
		t.Fatal("no recovery key")
	}
	f.call("POST", "managed/backups", workerChange{Revision: f.m.revision, Action: "activate", HostID: host.ID, HostRevision: host.Revision,
		PrivateKey: server.clientPEM, Recipient: recovery.Recipient, Time: "02:15", Timezone: "Asia/Kolkata"}, 200)
	f.call("POST", path, map[string]any{"revision": host.Revision}, 200)
	status := f.call("GET", "managed", nil, 200)
	if !strings.Contains(status, `"timezone":"Asia/Kolkata"`) || !strings.Contains(status, `"freshnessHours":26`) {
		t.Fatalf("managed status %s", status)
	}

	// A host check that does not finish, and a sign-in that fails.
	broken := newFakeSSH(t, func(string, io.Reader, io.Writer) uint32 { return 1 })
	redirectDial(t, broken)
	other, err := f.db.PutHost(t.Context(), state.Host{Name: "Broken", Role: "destination", IP: "9.9.9.9", SSHPort: 22, SSHUser: "pabu", HostKeyFingerprint: broken.fingerprint})
	if err != nil {
		t.Fatal(err)
	}
	f.call("POST", "hosts/"+itoa(other.ID)+"/prerequisites", map[string]any{"revision": other.Revision, "privateKey": broken.clientPEM}, 502)
	f.call("POST", "hosts/"+itoa(other.ID)+"/prerequisites", map[string]any{"revision": other.Revision, "privateKey": server.clientPEM}, 502)
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestBackupActivationReportsMissingPrerequisites(t *testing.T) {
	facts := strings.Replace(readyHostFacts, "python=3.11", "python=missing", 1)
	f := newManagedFixture(t, func(o *ManagedOptions) {
		o.backupTransport = func(_ context.Context, b *remoteSource, cmd string, w io.Writer) error {
			if cmd == hostcheck.Command() {
				_, err := io.WriteString(w, facts)
				return err
			}
			if cmd == "sudo -n "+probeSQLite && b.Sudo {
				_, err := io.WriteString(w, "ready\n")
				return err
			}
			return errors.New("unexpected command")
		}
	})
	host, err := f.db.PutHost(t.Context(), state.Host{Name: "Primary", Role: "source", IP: "1.1.1.1", SSHPort: 22, SSHUser: "pabu", HostKeyFingerprint: "SHA256:" + strings.Repeat("A", 43)})
	if err != nil {
		t.Fatal(err)
	}
	server := newFakeSSH(t, probeAnswer(readyHostFacts))
	var recovery struct{ Recipient string }
	_ = json.Unmarshal([]byte(f.call("POST", "managed/recovery-key", workerChange{Revision: f.m.revision, Action: "generate"}, 200)), &recovery)
	change := workerChange{Revision: f.m.revision, Action: "activate", HostID: host.ID, HostRevision: host.Revision, PrivateKey: server.clientPEM, Recipient: recovery.Recipient}
	out := f.call("POST", "managed/backups", change, 400)
	if !strings.Contains(out, "Python 3.8 or newer") {
		t.Fatalf("missing prerequisite not named: %s", out)
	}
	if rec := f.m.jobs.check(host.ID); rec == nil || rec.Result.Features[hostcheck.Backups].Ready {
		t.Fatal("report not saved for the dashboard")
	}
	// Database readable only through sudo: activation succeeds and uses sudo.
	facts = strings.Replace(readyHostFacts, "db=readable", "db=sudo", 1)
	f.call("POST", "managed/backups", change, 200)
	if !f.m.config.Backup.Sudo {
		t.Fatal("sudo not remembered for the snapshot")
	}
	change.Revision = f.m.revision
	change.Time, change.Timezone = "02:15", "Not/AZone"
	f.call("POST", "managed/backups", change, 400)
}

func TestRecoveryKeyVerification(t *testing.T) {
	id, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	other, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	file := "# created: fixture\n" + id.String() + "\n"
	recipient := id.Recipient().String()
	if !identityMatches(file, recipient) || !identityMatches(file, recipient+"\n") {
		t.Fatal("saved key did not match its recipient")
	}
	if identityMatches(other.String(), recipient) || identityMatches("garbage", recipient) || identityMatches(file, "age1bad") ||
		identityMatches(strings.Repeat("x", 17<<10), recipient) {
		t.Fatal("wrong key accepted")
	}
	f := newManagedFixture(t, nil)
	out := f.call("POST", "managed/recovery-key", workerChange{Revision: f.m.revision, Action: "verify", Identity: file, Recipient: recipient}, 200)
	if out != `{"matches":true}` {
		t.Fatalf("verify %s", out)
	}
	out = f.call("POST", "managed/recovery-key", workerChange{Revision: f.m.revision, Action: "verify", Identity: other.String(), Recipient: recipient}, 200)
	if out != `{"matches":false}` {
		t.Fatalf("verify %s", out)
	}
}

func TestManagedModeKeepsEnvironmentSafety(t *testing.T) {
	b := &remoteSource{ID: "vps-fixture", Recipient: "r", Time: "03:00", Timezone: "Europe/Berlin", Host: state.Host{IP: "1.1.1.1", SSHPort: 22, SSHUser: "pabu", HostKeyFingerprint: "fp", Name: "a", Revision: 1}}
	env := StageArchiveOptions{RetentionKeep: "14", MaxArchiveMB: "128", LedgerExport: "1", RecoveryVerifier: "verifier", RecoveryProfile: "profile", RescueMailbox: "/mailbox", StackStageDirectory: "/ignored"}
	got := managedArchiveOptions(b, env, func(s string) string { return "/state/managed-" + s })
	if got.RetentionKeep != "14" || got.MaxArchiveMB != "128" || got.LedgerExport != "1" || got.CaptureTimeout != remoteCaptureTimeout || got.remote != b ||
		got.RecoveryVerifier != "verifier" || got.RecoveryProfile != "profile" || got.RescueMailbox != "/mailbox" || got.StackStageDirectory != "" || !got.fullStack() {
		t.Fatalf("archive options %+v", got)
	}
	env.CaptureTimeout = "90s"
	if managedArchiveOptions(b, env, func(s string) string { return s }).CaptureTimeout != "90s" {
		t.Fatal("explicit capture timeout ignored")
	}
	sched := managedScheduleOptions(b, BackupScheduleOptions{MaxRetries: 3, CatchUp: true, ReplicaDirectory: "/replica", ReplicaMarker: "m", AutoQuarantine: true})
	if sched.MaxRetries != 3 || !sched.CatchUp || sched.ReplicaDirectory != "/replica" || sched.FreshnessHours != defaultManagedFreshnessHours ||
		sched.AutoQuarantine || sched.Timezone != "Europe/Berlin" || sched.Time != "03:00" {
		t.Fatalf("schedule options %+v", sched)
	}
	if managedScheduleOptions(b, BackupScheduleOptions{FreshnessHours: 50}).FreshnessHours != 50 {
		t.Fatal("explicit freshness ignored")
	}
	renamed := *b
	renamed.Host.Name, renamed.Host.Revision = "renamed", 7
	if renamed.scopeID() != b.scopeID() {
		t.Fatal("renaming the host changed the archive scope")
	}
	moved := *b
	moved.Host.IP = "2.2.2.2"
	if moved.scopeID() == b.scopeID() {
		t.Fatal("a different machine kept the archive scope")
	}
	if (&remoteSource{}).zone() != "UTC" || b.python("x") != "x" || (&remoteSource{Sudo: true}).python("x") != "sudo -n x" {
		t.Fatal("zone or sudo helper")
	}
}

func TestUpgradeOutcome(t *testing.T) {
	if upgradeOutcome(false, nil) != "unknown" || upgradeOutcome(true, nil) != "updated" || upgradeOutcome(true, io.EOF) != "unknown" {
		t.Fatal("receipt handling")
	}
}

func upgradeFakeHost(t *testing.T, facts string, exitCode uint32, receipt bool) *fakeSSH {
	return newFakeSSH(t, func(cmd string, in io.Reader, out io.Writer) uint32 {
		switch cmd {
		case hostcheck.Command():
			_, _ = io.WriteString(out, facts)
			return 0
		case "python3 -I -", "sudo -n python3 -I -":
			line, _ := bufio.NewReader(in).ReadString('\n')
			_, job, _ := strings.Cut(strings.TrimSpace(line), "'pabu-")
			job, stack, _ := strings.Cut(job, "'")
			if !strings.HasSuffix(stack, ", '/opt/pangolin'") {
				return 126
			}
			if receipt {
				_, _ = io.WriteString(out, "pabu-"+job+"\n")
			}
			return exitCode
		}
		return 127
	})
}

func TestRunUpgradeChecksPrerequisitesFirst(t *testing.T) {
	cases := []struct {
		name    string
		facts   string
		exit    uint32
		receipt bool
		want    string
		command string
	}{
		{"missing python", strings.Replace(readyHostFacts, "python=3.11", "python=missing", 1), 0, true, "prerequisites_missing", ""},
		{"direct", readyHostFacts, 0, true, "updated", "python3 -I -"},
		{"through sudo", strings.Replace(readyHostFacts, "docker=ok", "docker=sudo", 1), 0, true, "updated", "sudo -n python3 -I -"},
		{"preflight", readyHostFacts, 20, true, "preflight_failed", "python3 -I -"},
		{"backup", readyHostFacts, 21, true, "backup_failed", "python3 -I -"},
		{"rolled back", readyHostFacts, 22, true, "rolled_back", "python3 -I -"},
		{"rollback", readyHostFacts, 23, true, "rollback_failed", "python3 -I -"},
		{"recovery", readyHostFacts, 24, true, "recovery_required", "python3 -I -"},
		{"other exit", readyHostFacts, 2, true, "unknown", "python3 -I -"},
		{"no receipt", readyHostFacts, 0, false, "unknown", "python3 -I -"},
		{"probe fails", "garbage", 0, true, "connection_failed", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := upgradeFakeHost(t, tc.facts, tc.exit, tc.receipt)
			host := state.Host{ID: 4, Revision: 2, SSHUser: "pabu", HostKeyFingerprint: server.fingerprint}
			peer := enrollment{Address: server.addr.String(), SSHUser: "pabu", HostKeyFingerprint: server.fingerprint}
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			got, rec := runUpgrade(ctx, host, peer, server.signer, "1.2.3", "1.2.4", "pabu-FIXTURE")
			if got != tc.want {
				t.Fatalf("got %s want %s (ran %v)", got, tc.want, server.ran())
			}
			if tc.want != "connection_failed" && (rec == nil || rec.HostID != 4) {
				t.Fatal("prerequisite report missing")
			}
			ran := server.ran()
			if tc.command == "" {
				if len(ran) > 1 {
					t.Fatalf("upgrade ran despite missing prerequisites: %v", ran)
				}
				return
			}
			if ran[len(ran)-1] != tc.command {
				t.Fatalf("ran %v", ran)
			}
		})
	}
	server := upgradeFakeHost(t, readyHostFacts, 0, true)
	peer := enrollment{Address: server.addr.String(), SSHUser: "pabu", HostKeyFingerprint: "SHA256:wrong"}
	if got, _ := runUpgrade(t.Context(), state.Host{}, peer, server.signer, "1.2.3", "1.2.4", "pabu-X"); got != "connection_failed" {
		t.Fatalf("wrong host key accepted: %s", got)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	if got, _ := runUpgrade(t.Context(), state.Host{}, enrollment{Address: addr}, server.signer, "1.2.3", "1.2.4", "pabu-X"); got != "connection_failed" {
		t.Fatalf("closed port: %s", got)
	}
}

func TestManagedUpgradeEndpoint(t *testing.T) {
	server := upgradeFakeHost(t, readyHostFacts, 0, true)
	previousDial, previousCheck := upgradeDial, checkRelease
	upgradeDial = func(ctx context.Context, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", server.addr.String())
	}
	checkRelease = func(_ context.Context, installed string) (upstream.Report, error) {
		return upstream.Report{Installed: installed, Latest: "1.2.4", Status: upstream.UpdateAvailable, SameMajor: true}, nil
	}
	t.Cleanup(func() { upgradeDial, checkRelease = previousDial, previousCheck })
	f := newManagedFixture(t, nil)
	host, err := f.db.PutHost(t.Context(), state.Host{Name: "Primary", Role: "source", IP: "1.1.1.1", SSHPort: 22, SSHUser: "pabu", HostKeyFingerprint: server.fingerprint})
	if err != nil {
		t.Fatal(err)
	}
	body := map[string]any{"hostId": host.ID, "revision": host.Revision, "fingerprint": host.HostKeyFingerprint,
		"installed": "1.2.3", "target": "1.2.4", "confirmation": "UPDATE 1.1.1.1 TO 1.2.4", "privateKey": server.clientPEM}
	bad := map[string]any{}
	for k, v := range body {
		bad[k] = v
	}
	bad["confirmation"] = "UPDATE 1.1.1.1 TO 9.9.9"
	f.call("POST", "updates/apply", bad, 409)
	bad["confirmation"], bad["privateKey"] = body["confirmation"], "nope"
	f.call("POST", "updates/apply", bad, 400)
	bad["installed"] = "latest"
	f.call("POST", "updates/apply", bad, 400)
	f.call("POST", "updates/apply", body, 202)
	deadline := time.Now().Add(15 * time.Second)
	var status upgradeStatus
	for time.Now().Before(deadline) {
		_ = json.Unmarshal([]byte(f.call("GET", "updates/apply", nil, 200)), &status)
		if status.State != "running" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if status.State != "updated" || status.Installed != "1.2.4" {
		t.Fatalf("status %+v", status)
	}
	activity := f.call("GET", "activity", nil, 200)
	if !strings.Contains(activity, "pangolin_upgrade_started") || !strings.Contains(activity, "pangolin_upgrade_finished") {
		t.Fatalf("activity %s", activity)
	}
	if f.m.jobs.check(host.ID) == nil {
		t.Fatal("upgrade did not save the host report")
	}
	checkRelease = func(context.Context, string) (upstream.Report, error) {
		return upstream.Report{}, errors.New("offline")
	}
	f.call("POST", "updates/apply", body, 202)
	for time.Now().Before(deadline) {
		_ = json.Unmarshal([]byte(f.call("GET", "updates/apply", nil, 200)), &status)
		if status.State != "running" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if status.State != "release_rejected" {
		t.Fatalf("status %+v", status)
	}
}

func TestMoveHostsPrerequisites(t *testing.T) {
	src := newFakeSSH(t, probeAnswer(readyHostFacts))
	dstFacts := strings.NewReplacer("stack=present", "stack=absent", "ss=ok", "ss=missing").Replace(readyHostFacts)
	dst := newFakeSSH(t, probeAnswer(dstFacts))
	ctx := t.Context()
	hostFor := func(s *fakeSSH, id int64) state.Host {
		return state.Host{ID: id, Revision: 1, IP: s.addr.Addr().String(), SSHPort: s.addr.Port(), SSHUser: "pabu", HostKeyFingerprint: s.fingerprint}
	}
	sc, err := connectMove(ctx, hostFor(src, 1), src.signer)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sc.Close() }()
	dc, err := connectMove(ctx, hostFor(dst, 2), dst.signer)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dc.Close() }()
	e := &inventoryEndpoints{jobs: &operationHistory{}}
	plan := movePlan{src: hostFor(src, 1), dst: hostFor(dst, 2)}
	gaps := e.checkMoveHosts(ctx, plan, sc.Client, dc.Client)
	if !strings.Contains(gaps, "Destination is missing ss (iproute2)") || strings.Contains(gaps, "Source") {
		t.Fatalf("gaps %q", gaps)
	}
	if len(e.jobs.checks()) != 2 {
		t.Fatal("reports not saved")
	}
	if e.checkMoveHosts(ctx, plan, sc.Client, nil) != "" {
		t.Fatal("ready source reported a gap")
	}
	// moveSSH.run wraps scripts in sudo bash.
	if err := sc.run("true", nil, nil); err == nil {
		t.Fatal("fake host should refuse non-probe commands")
	}
	if got := src.ran(); !strings.HasPrefix(got[len(got)-1], "sudo -n bash -euo pipefail -c '") {
		t.Fatalf("ran %q", got[len(got)-1])
	}
	if _, err := connectMove(ctx, state.Host{IP: src.addr.Addr().String(), SSHPort: src.addr.Port(), SSHUser: "pabu", HostKeyFingerprint: "SHA256:wrong"}, src.signer); err == nil {
		t.Fatal("wrong host key accepted")
	}
	broken := newFakeSSH(t, func(string, io.Reader, io.Writer) uint32 { return 1 })
	bc, err := connectMove(ctx, hostFor(broken, 3), broken.signer)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = bc.Close() }()
	if !strings.Contains(e.checkMoveHosts(ctx, movePlan{src: hostFor(broken, 3)}, bc.Client, nil), "did not finish") {
		t.Fatal("unfinished probe not reported")
	}
}

func TestHostCheckHistory(t *testing.T) {
	dir := t.TempDir()
	h := &operationHistory{path: filepath.Join(dir, "ops")}
	ready := hostcheck.Result{Features: map[string]hostcheck.Feature{hostcheck.Backups: {Ready: true}}}
	missing := hostcheck.Result{Features: map[string]hostcheck.Feature{hostcheck.Backups: {Ready: false, Checks: []hostcheck.Check{{Label: "Python"}}}}}
	for i := range maxHostChecks + 3 {
		h.recordCheck(hostCheckRecord{HostID: int64(i + 1), CheckedAt: time.Unix(int64(i), 0), Result: ready})
	}
	if len(h.checks()) != maxHostChecks || h.check(1) != nil || h.check(maxHostChecks+3) == nil {
		t.Fatal("oldest reports were not dropped")
	}
	reopened, err := openHistory(h.path)
	if err != nil || len(reopened.Checks) != maxHostChecks {
		t.Fatalf("reports not persisted: %v", err)
	}
	if !backupsNewlyMissing(nil, hostCheckRecord{Result: missing}) || backupsNewlyMissing(nil, hostCheckRecord{Result: ready}) ||
		backupsNewlyMissing(&hostCheckRecord{Result: missing}, hostCheckRecord{Result: missing}) ||
		!backupsNewlyMissing(&hostCheckRecord{Result: ready}, hostCheckRecord{Result: missing}) {
		t.Fatal("alert transitions")
	}
	var nilHistory *operationHistory
	nilHistory.recordCheck(hostCheckRecord{})
	if nilHistory.checks() != nil || nilHistory.check(1) != nil {
		t.Fatal("nil history")
	}
	if fitProblem(strings.Repeat("x", 241), "short") != "short" || fitProblem("ok", "short") != "ok" {
		t.Fatal("fitProblem")
	}
	if missingSummary(ready, hostcheck.Backups) != "" || !strings.Contains(missingSummary(missing, hostcheck.Backups), "Python") {
		t.Fatal("missingSummary")
	}
}

func TestWatchBackupHostAlertsOnce(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := state.Open(filepath.Join(dir, "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	facts := strings.Replace(readyHostFacts, "db=readable", "db=missing", 1)
	host, err := db.PutHost(t.Context(), state.Host{Name: "Primary", Role: "source", IP: "93.184.216.34", SSHPort: 22, SSHUser: "pabu", HostKeyFingerprint: fixturePin})
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	b := &remoteSource{Host: host, transport: func(_ context.Context, _ *remoteSource, cmd string, w io.Writer) error {
		if calls.Add(1) == 2 {
			return errors.New("offline")
		}
		_, err := io.WriteString(w, facts)
		return err
	}}
	jobs := &operationHistory{}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { watchBackupHost(ctx, b, jobs, 5*time.Millisecond, db); close(done) }()
	for calls.Load() < 4 {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	entries, err := db.History(t.Context(), 50)
	if err != nil {
		t.Fatal(err)
	}
	alerts := 0
	for _, e := range entries {
		if e.Action == "host_prerequisites_missing" {
			alerts++
		}
	}
	if alerts != 1 {
		t.Fatalf("got %d alerts, want 1", alerts)
	}
	recordAudit(struct{}{}, "backup_sealed", "")
	recordAudit(db, "not_an_action", "")
}

func TestInterruptedOperationsAreRecorded(t *testing.T) {
	f := newManagedFixture(t, nil)
	f.m.jobs.reportMove(moveStatus{Revision: 1, Running: true})
	if err := f.m.jobs.reportUpgrade(upgradeStatus{State: "running"}); err != nil {
		t.Fatal(err)
	}
	f.restart()
	activity := f.call("GET", "activity", nil, 200)
	if strings.Count(activity, "pangolin_upgrade_finished")+strings.Count(activity, "migration_finished") != 2 {
		t.Fatalf("activity %s", activity)
	}
	if HostOperationRunning() {
		t.Fatal("no operation is running")
	}
	release, ok := beginHostOperation()
	if !ok || !HostOperationRunning() {
		t.Fatal("operation not reported")
	}
	release()
}

func TestRelevantFeaturesFollowRole(t *testing.T) {
	facts, err := hostcheck.Parse(strings.NewReader(readyHostFacts))
	if err != nil {
		t.Fatal(err)
	}
	installed := hostcheck.Evaluate(facts, "pabu")
	facts["stack"] = "absent"
	empty := hostcheck.Evaluate(facts, "pabu")
	for _, tc := range []struct {
		role   string
		result hostcheck.Result
		want   string
	}{
		{"destination", installed, hostcheck.MigrationDestination},
		{"either", empty, hostcheck.MigrationDestination},
		{"either", installed, hostcheck.Backups},
		{"source", empty, hostcheck.Backups},
	} {
		if got := relevantFeatures(tc.role, tc.result); got[0] != tc.want {
			t.Errorf("%s: %v", tc.role, got)
		}
	}
}

func TestWatchBackupHostSkipsStaleSource(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := state.Open(filepath.Join(dir, "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	private, err := db.PutHost(t.Context(), state.Host{Name: "Mesh", Role: "source", IP: "10.246.88.5", SSHPort: 22, SSHUser: "pabu", HostKeyFingerprint: fixturePin, CredentialRef: "mesh"})
	if err != nil {
		t.Fatal(err)
	}
	public, err := db.PutHost(t.Context(), state.Host{Name: "Public", Role: "source", IP: "93.184.216.34", SSHPort: 22, SSHUser: "pabu", HostKeyFingerprint: fixturePin})
	if err != nil {
		t.Fatal(err)
	}
	edited := public
	edited.SSHUser = "other"
	enrolled := map[string]enrollment{"mesh": {Address: "10.246.88.5:22", SSHUser: "pabu", HostKeyFingerprint: fixturePin}}
	cases := []struct {
		name string
		src  remoteSource
		db   any
		want bool
	}{
		{"enrollment removed", remoteSource{Host: private}, db, false},
		{"enrollment changed", remoteSource{Host: private, enrollments: map[string]enrollment{"mesh": {Address: "10.246.88.5:2222", SSHUser: "pabu", HostKeyFingerprint: fixturePin}}}, db, false},
		{"host edited", remoteSource{Host: edited}, db, false},
		{"host deleted", remoteSource{Host: state.Host{ID: 99, IP: "93.184.216.34", SSHPort: 22, SSHUser: "pabu", HostKeyFingerprint: fixturePin}}, db, false},
		{"no store", remoteSource{Host: public}, struct{}{}, false},
		{"enrolled private", remoteSource{Host: private, enrollments: enrolled}, db, true},
		{"public", remoteSource{Host: public}, db, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			b := tc.src
			b.transport = func(_ context.Context, _ *remoteSource, _ string, w io.Writer) error {
				calls.Add(1)
				_, err := io.WriteString(w, readyHostFacts)
				return err
			}
			if got := b.currentSource(t.Context(), tc.db); got != tc.want {
				t.Fatalf("currentSource = %v, want %v", got, tc.want)
			}
			jobs := &operationHistory{}
			jobs.recordCheck(hostCheckRecord{HostID: b.Host.ID, Revision: b.Host.Revision, CheckedAt: time.Now()})
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})
			go func() { watchBackupHost(ctx, &b, jobs, time.Hour, tc.db); close(done) }()
			deadline := time.Now().Add(2 * time.Second)
			for tc.want && calls.Load() == 0 && time.Now().Before(deadline) {
				time.Sleep(5 * time.Millisecond)
			}
			if !tc.want {
				time.Sleep(50 * time.Millisecond)
			}
			cancel()
			<-done
			if (calls.Load() > 0) != tc.want {
				t.Fatalf("signed in %d times, want signed in = %v", calls.Load(), tc.want)
			}
			if rec := jobs.check(b.Host.ID); rec == nil || rec.Failed == tc.want {
				t.Fatalf("stored report = %+v, want failed = %v", rec, !tc.want)
			}
		})
	}
}
