//go:build linux

package controller

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/hhftechnology/pangolin-backup-update/internal/dnsobserve"
	"github.com/hhftechnology/pangolin-backup-update/internal/rescueproof"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
	"golang.org/x/crypto/ssh"
)

type migrationFlow struct {
	h         http.Handler
	e         *inventoryEndpoints
	src, dst  state.Host
	dashboard string
	// srcIP and dstIP are the public service addresses. They equal the SSH
	// addresses unless the flow uses private enrolled SSH.
	srcIP, dstIP string
}

// privateMoveEnrollments enroll private VPC SSH addresses with the public
// service IPv4 each host serves Pangolin on.
const privateMoveEnrollments = `{"src_key":{"address":"10.0.0.1:22","sshUser":"pabu","hostKeyFingerprint":"` + fixturePin +
	`","serviceIPv4":"93.184.216.34"},"dst_key":{"address":"10.0.0.2:22","sshUser":"pabu","hostKeyFingerprint":"SHA256:BAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA","serviceIPv4":"9.9.9.9"}}`

// newMigrationFlow builds a saved move with current recovery evidence, the
// same way the dashboard does, so the migration gate admits a move review.
//
// With private set, both hosts use private SSH addresses enrolled with their
// public service IPv4, the way a VPC or tailnet deployment does.
func newMigrationFlow(t *testing.T, private ...bool) migrationFlow {
	t.Helper()
	return newMigrationFlowWith(t, flowOptions{private: len(private) == 1 && private[0]})
}

// flowOptions vary the saved move: private SSH, a move mode and the DNS
// provider of every record.
type flowOptions struct {
	private  bool
	mode     string
	provider string
}

func newMigrationFlowWith(t *testing.T, o flowOptions) migrationFlow {
	t.Helper()
	usePrivate := o.private
	pub, signer, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ageKey, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	opts := StageArchiveOptions{
		ID: "migration-backup", Recipient: ageKey.Recipient().String(), StageDirectory: t.TempDir(),
		VaultDirectory: t.TempDir(), StackStageDirectory: t.TempDir(), SQLiteSourceDirectory: t.TempDir(),
		RetentionScopeID: "migration", RecoveryVerifier: hex.EncodeToString(pub), RecoveryProfile: rescueproof.ProfileWithoutCrowdSec,
	}
	for _, dir := range []string{opts.StageDirectory, opts.VaultDirectory, opts.StackStageDirectory, opts.SQLiteSourceDirectory} {
		if err := os.Chmod(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	inventoryOpts := InventoryOptions{StageArchive: opts}
	if usePrivate {
		inventoryOpts.EnrollmentsJSON = privateMoveEnrollments
	}
	h, e := inventoryFixture(t, inventoryOpts)
	req := func(method, path string, body any) *httptest.ResponseRecorder {
		return inventoryRequest(t, h, method, path, body, inventoryOrigin, true)
	}
	srcInput := fixtureHost()
	input := fixtureHost()
	input.Name, input.Role, input.IP, input.HostKeyFingerprint = "Other host", "destination", "9.9.9.9", "SHA256:BAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	if usePrivate {
		srcInput.IP, srcInput.CredentialRef = "10.0.0.1", "src_key"
		input.IP, input.CredentialRef = "10.0.0.2", "dst_key"
	}
	src := assertDecoded[state.Host](t, req("POST", "/hosts", srcInput), 201)
	dst := assertDecoded[state.Host](t, req("POST", "/hosts", input), 201)
	domain := domainPayload{Name: "dashboard.example.org", HostID: src.ID, RecordType: "A", Provider: "cloudflare", ZoneID: strings.Repeat("a", 32), ExpectedIP: "93.184.216.34"}
	if o.provider != "" && o.provider != "cloudflare" {
		domain.Provider, domain.ZoneID = o.provider, ""
	}
	rec := assertDecoded[state.Domain](t, req("POST", "/domains", domain), 201)
	domain.Name = "app.example.org"
	resource := assertDecoded[state.Domain](t, req("POST", "/domains", domain), 201)
	e.moveChecksJSON = `{"dashboard":"dashboard.example.org","routes":[{"hostname":"app.example.org","path":"/ready","sha256":"` + strings.Repeat("a", 64) + `","newtPeerSHA256":"` + strings.Repeat("b", 64) + `"}]}`
	revision := int64(0)
	assertStatus(t, req("PUT", "/rehearsal-draft", rehearsalPayload{ExpectedRevision: &revision, SourceID: src.ID, DestinationID: dst.ID, DomainIDs: []int64{rec.ID, resource.ID}, DestinationIPv4: "9.9.9.9", MoveMode: o.mode}), 200)

	data := []byte("stable fixture encrypted-file bytes")
	digest := sha256.Sum256(data)
	now := time.Now()
	challenge := rescueproof.Challenge{Nonce: strings.Repeat("a", 64), Scope: e.archive.scope, ArchiveSHA256: hex.EncodeToString(digest[:]),
		IssuedAt: now.Unix(), ExpiresAt: now.Add(time.Minute).Unix(), Profile: opts.RecoveryProfile, StageJobID: "job-1", StageReviewSHA256: strings.Repeat("f", 64)}
	if err := e.archive.db.ReserveScopedStageArchive(t.Context(), opts.ID, now, e.archive.scope); err != nil {
		t.Fatal(err)
	}
	if err := e.archive.db.FinishStageArchive(t.Context(), opts.ID, challenge.ArchiveSHA256, now); err != nil {
		t.Fatal(err)
	}
	if err := e.archive.verifier.db.IssueRecoveryChallenge(t.Context(), opts.ID, e.archive.verifier.fingerprint, challenge, now); err != nil {
		t.Fatal(err)
	}
	receipt, err := rescueproof.Sign(challenge, signer, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.archive.verifier.db.RecordRecoveryReceipt(t.Context(), opts.ID, e.archive.verifier.fingerprint, receipt, now); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(opts.VaultDirectory, opts.ID+".age"), data, 0600); err != nil {
		t.Fatal(err)
	}
	body := rehearsalRecoverySelection{Revision: 1, BackupID: opts.ID, Digest: challenge.ArchiveSHA256, JobID: challenge.StageJobID, Review: challenge.StageReviewSHA256, CompletedAt: receipt.CompletedAt}
	assertStatus(t, req("POST", "/rehearsal-draft/recovery-reference", body), 204)
	e.settings.canonicalOrigin = inventoryOrigin
	stubProofAnswers(t)
	return migrationFlow{h: h, e: e, src: src, dst: dst, dashboard: rec.Name, srcIP: "93.184.216.34", dstIP: "9.9.9.9"}
}

func (f migrationFlow) gate(t *testing.T) migrationGate {
	t.Helper()
	gate := assertDecoded[migrationGate](t, inventoryRequest(t, f.h, "GET", "/rehearsal-draft/migration-gate/1", nil, inventoryOrigin, true), 200)
	if gate.ManagedDashboard != f.dashboard || f.e.jobs.review.digest == "" {
		t.Fatalf("gate did not admit a managed move: %+v", gate)
	}
	return gate
}

func (f migrationFlow) post(t *testing.T, suffix string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	return f.postAt(t, 1, suffix, body)
}

func (f migrationFlow) postAt(t *testing.T, revision int64, suffix string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", inventoryOrigin+"/api/v1/managed-migration/"+strconv.FormatInt(revision, 10)+suffix, strings.NewReader(string(data)))
	r.RemoteAddr = "127.0.0.1:4321"
	r.Header.Set("Origin", inventoryOrigin)
	r.Header.Set("Content-Type", "application/json")
	r.SetBasicAuth("operator", inventoryToken)
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}

func (f migrationFlow) status(t *testing.T) moveStatus {
	t.Helper()
	return assertDecoded[moveStatus](t, inventoryRequest(t, f.h, "GET", "/managed-migration/1", nil, "", true), 200)
}

// redirectMoves sends each saved host's SSH session to its in-process fake.
func redirectMoves(t *testing.T, hosts map[string]*fakeSSH) {
	t.Helper()
	previous := dialMove
	dialMove = func(ctx context.Context, h state.Host, signer ssh.Signer) (moveSSH, error) {
		fake, ok := hosts[h.IP]
		if !ok {
			return moveSSH{}, errors.New("unknown host")
		}
		h.IP, h.SSHPort, h.HostKeyFingerprint = fake.addr.Addr().String(), fake.addr.Port(), fake.fingerprint
		return connectMove(ctx, h, signer)
	}
	t.Cleanup(func() { dialMove = previous })
}

func stubMoveDNS(t *testing.T, status string, err error) {
	t.Helper()
	previous := observeDNS
	observeDNS = func(context.Context, dnsobserve.Resolver, string, netip.Addr) (dnsobserve.Observation, error) {
		return dnsobserve.Observation{Status: status}, err
	}
	t.Cleanup(func() { observeDNS = previous })
}

func waitForMove(t *testing.T, f migrationFlow) moveStatus {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		s := f.status(t)
		if !s.Running && s.Outcome != "" {
			return s
		}
		if time.Now().After(deadline) {
			t.Fatalf("move did not finish: %+v", s)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func historyActions(t *testing.T, e *inventoryEndpoints) []string {
	t.Helper()
	store, ok := e.db.(*state.Store)
	if !ok {
		t.Fatal("inventory store is not the state store")
	}
	page, _, err := store.HistoryPage(t.Context(), 0, "", 50)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, entry := range page {
		out = append(out, entry.Action+" "+entry.Subject)
	}
	return out
}

func TestManagedMoveThroughTheAPI(t *testing.T) {
	f := newMigrationFlow(t)
	destinationFacts := strings.Replace(readyHostFacts, "stack=present", "stack=absent", 1)
	source := newFakeSSH(t, moveHostAnswer(readyHostFacts, true, true))
	destination := newFakeSSH(t, moveHostAnswer(destinationFacts, true, true))
	redirectMoves(t, map[string]*fakeSSH{f.src.IP: source, f.dst.IP: destination})
	stubMoveDNS(t, "match", nil)

	gate := f.gate(t)
	keys := map[string]any{"planSha256": gate.PlanSHA256, "dashboard": f.dashboard, "sourceKey": source.clientPEM, "destinationKey": destination.clientPEM}
	if w := f.post(t, "/preflight", map[string]any{"planSha256": gate.PlanSHA256, "dashboard": f.dashboard, "sourceKey": "not a key", "destinationKey": destination.clientPEM}); w.Code != 400 {
		t.Fatalf("bad key returned %d", w.Code)
	}
	if w := f.post(t, "/preflight", map[string]any{"planSha256": gate.PlanSHA256, "dashboard": "app.example.org", "sourceKey": source.clientPEM, "destinationKey": destination.clientPEM}); w.Code != 409 {
		t.Fatalf("another dashboard returned %d", w.Code)
	}
	release, ok := beginHostOperation()
	if !ok {
		t.Fatal("host operation already running")
	}
	if w := f.post(t, "/preflight", keys); w.Code != 409 || !strings.Contains(w.Body.String(), "already running") {
		t.Fatalf("preflight during another operation returned %d", w.Code)
	}
	release()
	w := f.post(t, "/preflight", keys)
	var access moveAccess
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &access) != nil || access != testAccess {
		t.Fatalf("preflight returned %d %s", w.Code, w.Body.String())
	}

	start := map[string]any{"confirmation": "MOVE " + f.dst.IP, "confirmedAccess": access, "token": "cf-token"}
	for k, v := range keys {
		start[k] = v
	}
	missingToken := map[string]any{}
	for k, v := range start {
		missingToken[k] = v
	}
	delete(missingToken, "token")
	if w := f.post(t, "", missingToken); w.Code != 400 {
		t.Fatalf("cutover without a token returned %d", w.Code)
	}
	if w := f.post(t, "", start); w.Code != 202 {
		t.Fatalf("cutover returned %d %s", w.Code, w.Body.String())
	}
	done := waitForMove(t, f)
	// The fake source refuses the layout check, so nothing was changed.
	if done.Outcome != "unchanged" || !strings.Contains(done.Stage, "Source layout") {
		t.Fatalf("unexpected move result %+v", done)
	}
	actions := strings.Join(historyActions(t, f.e), "\n")
	if !strings.Contains(actions, "migration_started revision 1") || !strings.Contains(actions, "migration_finished unchanged 0/2 records") {
		t.Fatalf("move not recorded in activity:\n%s", actions)
	}
	if f.e.jobs.review.digest != "" {
		t.Fatal("the review was not used up by the move")
	}
	if w := f.post(t, "", start); w.Code != 409 {
		t.Fatalf("reusing a spent review returned %d", w.Code)
	}
}

func TestManagedMoveStopsBeforeChanges(t *testing.T) {
	destinationFacts := strings.Replace(readyHostFacts, "stack=present", "stack=absent", 1)
	cases := map[string]struct {
		dnsStatus string
		dnsErr    error
		hosts     func(src, dst *fakeSSH) map[string]*fakeSSH
		stage     string
	}{
		"source DNS differs": {"mismatch", nil, nil, "Public source DNS"},
		"source DNS fails":   {"", errors.New("timeout"), nil, "Public source DNS"},
		"source unreachable": {"match", nil, func(_, dst *fakeSSH) map[string]*fakeSSH { return map[string]*fakeSSH{"9.9.9.9": dst} }, "Source SSH"},
		"destination unreachable": {"match", nil, func(src, _ *fakeSSH) map[string]*fakeSSH {
			return map[string]*fakeSSH{"93.184.216.34": src}
		}, "Destination SSH"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := newMigrationFlow(t)
			source := newFakeSSH(t, moveHostAnswer(readyHostFacts, true, true))
			destination := newFakeSSH(t, moveHostAnswer(destinationFacts, true, true))
			redirectMoves(t, map[string]*fakeSSH{f.src.IP: source, f.dst.IP: destination})
			gate := f.gate(t)
			body := map[string]any{"planSha256": gate.PlanSHA256, "dashboard": f.dashboard, "sourceKey": source.clientPEM, "destinationKey": destination.clientPEM}
			w := f.post(t, "/preflight", body)
			if w.Code != 200 {
				t.Fatalf("preflight returned %d %s", w.Code, w.Body.String())
			}
			body["confirmation"], body["confirmedAccess"], body["token"] = "MOVE "+f.dst.IP, testAccess, "cf-token"
			stubMoveDNS(t, c.dnsStatus, c.dnsErr)
			if c.hosts != nil {
				redirectMoves(t, c.hosts(source, destination))
			}
			if w := f.post(t, "", body); w.Code != 202 {
				t.Fatalf("cutover returned %d %s", w.Code, w.Body.String())
			}
			done := waitForMove(t, f)
			if done.Outcome != "unchanged" || !strings.Contains(done.Stage, c.stage) {
				t.Fatalf("unexpected result %+v", done)
			}
		})
	}
}
