package controller

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/hhftechnology/pangolin-backup-update/internal/rescueproof"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func TestRecoveryReceiptRequiresCurrentChallengeAndMatchingVaultCopy(t *testing.T) {
	for _, profile := range []string{"", rescueproof.ProfileWithoutCrowdSec} {
		t.Run(rescueproof.Challenge{Profile: profile}.RequiredProfile(), func(t *testing.T) {
			checkRecoveryEnrollment(t, profile)
		})
	}
}

func checkRecoveryEnrollment(t *testing.T, profile string) {
	t.Helper()
	pub, signer, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ageKey, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	opts := StageArchiveOptions{
		ID: "receipt-source", Recipient: ageKey.Recipient().String(),
		StageDirectory: t.TempDir(), VaultDirectory: t.TempDir(), StackStageDirectory: t.TempDir(),
		SQLiteSourceDirectory: t.TempDir(), RetentionScopeID: "source", RecoveryVerifier: hex.EncodeToString(pub), RecoveryProfile: profile,
	}
	for _, d := range []string{opts.StageDirectory, opts.VaultDirectory, opts.SQLiteSourceDirectory, opts.StackStageDirectory} {
		if err := os.Chmod(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	h, endpoint := inventoryFixture(t, InventoryOptions{StageArchive: opts})
	const route = "/staged-archives/receipt-source/"
	archive := []byte("known local test archive")
	sum := sha256.Sum256(archive)
	digest := hex.EncodeToString(sum[:])
	now := time.Now()
	for id, scope := range map[string]string{opts.ID: endpoint.archive.scope, "unscoped": "", "other": endpoint.archive.scope} {
		if err := endpoint.archive.db.ReserveScopedStageArchive(t.Context(), id, now, scope); err != nil {
			t.Fatal(err)
		}
		if err := endpoint.archive.db.FinishStageArchive(t.Context(), id, digest, now); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(opts.VaultDirectory, opts.ID+".age")
	if err := os.WriteFile(file, archive, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(opts.VaultDirectory, "other.age"), archive, 0600); err != nil {
		t.Fatal(err)
	}
	selected := map[string]string{"ciphertextSHA256": digest}
	request := func(path string, body any) *httptest.ResponseRecorder {
		return inventoryRequest(t, h, http.MethodPost, path, body, inventoryOrigin, true)
	}
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, route+"recovery-challenge", selected, inventoryOrigin, false), http.StatusUnauthorized)
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, route+"recovery-challenge", selected, "https://other.example.test", true), http.StatusForbidden)
	challenge := assertDecoded[rescueproof.Challenge](t, request(route+"recovery-challenge", selected), http.StatusCreated)
	if challenge.Profile != profile {
		t.Fatal("controller did not bind the enrolled profile")
	}
	different := challenge
	if profile == "" {
		different.Profile = rescueproof.ProfileWithoutCrowdSec
	} else {
		different.Profile = ""
	}
	otherProfile, err := rescueproof.Sign(different, signer, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	assertStatus(t, request(route+"recovery-receipt", otherProfile), http.StatusConflict)
	resumed := assertDecoded[rescueproof.Challenge](t, request(route+"recovery-challenge", selected), http.StatusOK)
	if resumed != challenge {
		t.Fatal("retry changed the nonce, expiry or scope")
	}
	assertStatus(t, request("/staged-archives/other/recovery-challenge", selected), http.StatusConflict)
	assertStatus(t, request(route+"recovery-challenge", map[string]string{"ciphertextSHA256": strings.Repeat("f", 64)}), http.StatusConflict)
	assertStatus(t, request("/staged-archives/unscoped/recovery-challenge", selected), http.StatusConflict)
	minted := challenge
	minted.Nonce = strings.Repeat("a", 64)
	fake, err := rescueproof.Sign(minted, signer, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	assertStatus(t, request(route+"recovery-receipt", fake), http.StatusConflict)
	receipt, err := rescueproof.Sign(challenge, signer, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	assertStatus(t, request("/staged-archives/other/recovery-receipt", receipt), http.StatusConflict)
	bad := receipt
	bad.Signature = strings.Repeat("0", 128)
	assertStatus(t, request(route+"recovery-receipt", bad), http.StatusConflict)
	if err := os.WriteFile(file, []byte("changed stored file"), 0600); err != nil {
		t.Fatal(err)
	}
	assertStatus(t, request(route+"recovery-receipt", receipt), http.StatusConflict)
	if err := os.WriteFile(file, archive, 0600); err != nil {
		t.Fatal(err)
	}
	assertStatus(t, request(route+"recovery-receipt", receipt), http.StatusOK)
	historyResponse := inventoryRequest(t, h, http.MethodGet, stageArchivePath, nil, "", true)
	history := assertDecoded[stageArchiveResponse](t, historyResponse, http.StatusOK)
	for _, entry := range history.History {
		if entry.ID == opts.ID {
			if entry.RecoveryVerifiedAt == nil || entry.RecoveryVerifiedAt.Unix() != receipt.CompletedAt || entry.RecoveryProfile != receipt.Profile {
				t.Fatal("accepted rehearsal unavailable in backup history")
			}
		} else if entry.RecoveryVerifiedAt != nil {
			t.Fatal("rehearsal date attached to the wrong archive")
		}
	}
	if strings.Contains(historyResponse.Body.String(), receipt.Signature) ||
		strings.Contains(historyResponse.Body.String(), challenge.Nonce) {
		t.Fatal("history exposed full recovery evidence")
	}
	assertStatus(t, request(route+"recovery-receipt", receipt), http.StatusConflict)
	if got, err := os.ReadFile(file); err != nil || string(got) != string(archive) {
		t.Fatalf("accepting a receipt touched the vault: %v", err)
	}
}

// Exercises the signed receipt store through the authenticated migration API.
// The stored receipt fixture is signed by the provisioned test key.
func TestMigrationRecoveryReferenceBindsExactDraftAndCiphertext(t *testing.T) {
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
	h, e := inventoryFixture(t, InventoryOptions{StageArchive: opts})
	req := func(method, path string, body any) *httptest.ResponseRecorder {
		return inventoryRequest(t, h, method, path, body, inventoryOrigin, true)
	}
	src := assertDecoded[state.Host](t, req("POST", "/hosts", fixtureHost()), 201)
	input := fixtureHost()
	input.Name, input.Role, input.IP, input.HostKeyFingerprint = "Other host", "destination", "9.9.9.9", "SHA256:BAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	dst := assertDecoded[state.Host](t, req("POST", "/hosts", input), 201)
	domain := domainPayload{Name: "dashboard.example.org", HostID: src.ID, RecordType: "A", Provider: "cloudflare", ZoneID: strings.Repeat("a", 32), ExpectedIP: src.IP}
	rec := assertDecoded[state.Domain](t, req("POST", "/domains", domain), 201)
	domain.Name = "app.example.org"
	resource := assertDecoded[state.Domain](t, req("POST", "/domains", domain), 201)
	e.moveChecksJSON = `{"dashboard":"dashboard.example.org","routes":[{"hostname":"app.example.org","path":"/ready","sha256":"` + strings.Repeat("a", 64) + `","newtPeerSHA256":"` + strings.Repeat("b", 64) + `"}]}`
	revision := int64(0)
	draftPayload := rehearsalPayload{ExpectedRevision: &revision, SourceID: src.ID, DestinationID: dst.ID, DomainIDs: []int64{rec.ID, resource.ID}, DestinationIPv4: dst.IP}
	assertStatus(t, req("PUT", "/rehearsal-draft", draftPayload), 200)
	const gatePath = "/rehearsal-draft/migration-gate/1"
	assertStatus(t, inventoryRequest(t, h, "GET", gatePath, nil, "", false), 401)
	assertStatus(t, req("GET", "/rehearsal-draft/migration-gate/2", nil), 409)
	assertStatus(t, req("POST", gatePath, nil), 405)
	blank := assertDecoded[migrationGate](t, req("GET", gatePath, nil), 200)
	if blank.CutoverAllowed || blank.Recovery != "not-attached" || blank.ArchiveSHA256 != "" ||
		!isRetentionDigest(blank.PlanSHA256) || !slices.Contains(blank.Blockers, "verified_restore_required") {
		t.Fatalf("unattached migration gate: %+v", blank)
	}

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
	store := e.archive.verifier.db
	fingerprint := e.archive.verifier.fingerprint
	if err := store.IssueRecoveryChallenge(t.Context(), opts.ID, fingerprint, challenge, now); err != nil {
		t.Fatal(err)
	}
	receipt, err := rescueproof.Sign(challenge, signer, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.RecordRecoveryReceipt(t.Context(), opts.ID, fingerprint, receipt, now); err != nil {
		t.Fatal(err)
	}
	body := rehearsalRecoverySelection{Revision: 1, BackupID: opts.ID, Digest: challenge.ArchiveSHA256, JobID: challenge.StageJobID, Review: challenge.StageReviewSHA256, CompletedAt: receipt.CompletedAt}
	const path = "/rehearsal-draft/recovery-reference"
	assertStatus(t, inventoryRequest(t, h, "POST", path, body, inventoryOrigin, false), 401)
	assertStatus(t, inventoryRequest(t, h, "POST", path, body, "https://untrusted.example.test", true), 403)
	assertStatus(t, req("POST", path, body), 409) // No confirmed vault bytes.
	file := filepath.Join(opts.VaultDirectory, opts.ID+".age")
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	wrong := body
	wrong.JobID = "other-job"
	assertStatus(t, req("POST", path, wrong), 409)
	assertStatus(t, req("POST", path, body), 204)
	assertStatus(t, req("POST", path, body), 204)
	saved := assertDecoded[rehearsalResponse](t, req("GET", "/rehearsal-draft", nil), 200).Draft
	ref := saved.RecoveryReference
	if ref == nil || ref.StageJobID != body.JobID || ref.CiphertextSHA256 != body.Digest ||
		ref.StageReviewSHA256 != body.Review || ref.CompletedAt != receipt.CompletedAt ||
		!slices.Contains(saved.Blockers, "cutover_not_available") || !slices.Contains(saved.Blockers, "verified_restore_required") {
		t.Fatalf("reference or held gates did not persist: %+v", saved)
	}
	boundResponse := req("GET", gatePath, nil)
	bound := assertDecoded[migrationGate](t, boundResponse, 200)
	if bound.CutoverAllowed || bound.Recovery != "isolated-only" || bound.ArchiveSHA256 != body.Digest ||
		!isRetentionDigest(bound.PlanSHA256) || bound.PlanSHA256 == blank.PlanSHA256 ||
		slices.Contains(bound.Blockers, "verified_restore_required") ||
		!slices.Contains(bound.Blockers, "destination_service_verification_required") ||
		!slices.Contains(bound.Blockers, "authoritative_dns_required") || !slices.Contains(bound.Blockers, "cutover_not_available") {
		t.Fatalf("isolated verification incorrectly classified: %+v", bound)
	}
	privateDraft, err := e.db.Rehearsal(t.Context())
	if err != nil || privateDraft == nil || !isRetentionDigest(privateDraft.InventoryIdentitySHA256) {
		t.Fatalf("missing private inventory identity: %v", err)
	}
	if strings.Contains(boundResponse.Body.String(), receipt.Signature) || strings.Contains(boundResponse.Body.String(), privateDraft.InventoryIdentitySHA256) {
		t.Fatal("migration gate returned private binding material")
	}
	again := assertDecoded[migrationGate](t, req("GET", gatePath, nil), 200)
	if again.PlanSHA256 != bound.PlanSHA256 {
		t.Fatal("unchanged gate binding was not stable")
	}
	review := e.jobs.review
	plan, ok := e.movePlan(t.Context(), privateDraft, review, rec.Name)
	if !ok || !plan.current(t.Context()) || bound.ManagedDashboard != rec.Name {
		t.Fatal("current proof and enrolled checks should admit a plan")
	}
	// Missing SSH keys stop these requests before any connection. A direct
	// cutover must be held even earlier, until its exact access review matches.
	e.settings.canonicalOrigin = inventoryOrigin
	move := map[string]any{"planSha256": bound.PlanSHA256, "dashboard": rec.Name}
	post := func(suffix string, code int) {
		t.Helper()
		data, err := json.Marshal(move)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("POST", inventoryOrigin+"/api/v1/managed-migration/1"+suffix, strings.NewReader(string(data)))
		r.RemoteAddr = "127.0.0.1:4321"
		r.Header.Set("Origin", inventoryOrigin)
		r.Header.Set("Content-Type", "application/json")
		r.SetBasicAuth("operator", inventoryToken)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		assertStatus(t, w, code)
	}
	post("/preflight", 400)
	move["confirmation"] = "MOVE " + dst.IP
	post("", 409)
	e.jobs.review.access = testAccess
	mismatch := testAccess
	mismatch.GID++
	move["confirmedAccess"] = mismatch
	post("", 409)
	move["confirmedAccess"] = testAccess
	post("", 400)
	if _, ok := e.movePlan(t.Context(), privateDraft, review, resource.Name); ok {
		t.Fatal("dashboard substitution accepted")
	}
	originalChecks := e.moveChecksJSON
	e.moveChecksJSON = strings.Replace(originalChecks, "/ready", "/changed", 1)
	if plan.current(t.Context()) {
		t.Fatal("review survived a change to the route roster")
	}
	e.moveChecksJSON = originalChecks
	expired := review
	expired.expires = time.Now().Add(-time.Second)
	if _, ok := e.movePlan(t.Context(), privateDraft, expired, rec.Name); ok {
		t.Fatal("expired review accepted")
	}
	if err := os.WriteFile(file, []byte("changed vault copy"), 0600); err != nil {
		t.Fatal(err)
	}
	if plan.current(t.Context()) {
		t.Fatal("review survived changed archive")
	}
	if _, ok := e.movePlan(t.Context(), privateDraft, review, rec.Name); ok {
		t.Fatal("stale recovery admitted")
	}
	changed := assertDecoded[migrationGate](t, req("GET", gatePath, nil), 200)
	if changed.CutoverAllowed || changed.Recovery != "not-current" || changed.ArchiveSHA256 != "" || e.jobs.review.digest != "" ||
		changed.PlanSHA256 == bound.PlanSHA256 || !slices.Contains(changed.Blockers, "verified_restore_required") {
		t.Fatalf("changed archive still admitted: %+v", changed)
	}

	revision = 1
	assertStatus(t, req("PUT", "/rehearsal-draft", draftPayload), 200)
	assertStatus(t, req("GET", gatePath, nil), 409)
	assertStatus(t, req("POST", path, body), 409)
	if d := assertDecoded[rehearsalResponse](t, req("GET", "/rehearsal-draft", nil), 200).Draft; d.Revision != 2 || d.RecoveryReference != nil {
		t.Fatalf("a new revision inherited a historical reference: %+v", d)
	}
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	if plan.current(t.Context()) {
		t.Fatal("old approval survived a new draft")
	}
}

func TestManagedMoveCheckRoster(t *testing.T) {
	var draft state.RehearsalDraft
	draft.Selection.DestinationIPv4 = "9.9.9.9"
	draft.Records = []state.RehearsalRecord{{Name: "dashboard.example.org"}, {Name: "app.example.org"}}
	draft.RecoveryReference = &state.RehearsalRecoveryReference{Profile: rescueproof.Profile}
	digest := strings.Repeat("a", 64)
	route := moveRoute{Hostname: "app.example.org", Path: "/marker", Peer: digest, SHA256: digest}
	checks := moveChecks{Dashboard: "dashboard.example.org", Routes: []moveRoute{route}, DenySHA256: digest}
	require := func(want bool) {
		t.Helper()
		data, err := json.Marshal(checks)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := parseMoveChecks(string(data), &draft); ok != want {
			t.Fatalf("accepted=%v, want %v", ok, want)
		}
	}
	require(true)
	checks.DenySHA256 = ""
	require(false)
	draft.RecoveryReference.Profile = rescueproof.ProfileWithoutCrowdSec
	require(true)
	checks.Routes[0].Peer = ""
	require(false)
	checks.Routes = []moveRoute{route, route}
	require(false)
	checks.Routes = []moveRoute{route}
	draft.Records = append(draft.Records, state.RehearsalRecord{Name: "missing.example.org"})
	require(false)
	draft.Records = draft.Records[:2]
	checks.Routes[0].Path = "/../bad"
	require(false)
	checks.Routes[0] = route
	draft.RecoveryReference = nil
	require(false)
}
