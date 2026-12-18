package controller

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/hhftechnology/pangolin-backup-update/internal/rescueproof"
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
