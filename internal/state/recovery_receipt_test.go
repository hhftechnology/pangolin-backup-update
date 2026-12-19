package state

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/rescueproof"
)

func TestRecoveryReceiptSurvivesRestartWithoutReplay(t *testing.T) {
	for _, profile := range []string{"", rescueproof.ProfileWithoutCrowdSec} {
		t.Run(rescueproof.Challenge{Profile: profile}.RequiredProfile(), func(t *testing.T) {
			for _, job := range []string{"", "prepared-job"} {
				t.Run("job="+job, func(t *testing.T) { checkReceiptRestart(t, profile, job) })
			}
		})
	}
}

func checkReceiptRestart(t *testing.T, profile, job string) {
	t.Helper()
	ctx := t.Context()
	dbPath := filepath.Join(privateTempDir(t), "state.sqlite")
	s, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	now := time.Unix(1900000000, 0)
	c := rescueproof.Challenge{
		Nonce: strings.Repeat("a", 64), Scope: strings.Repeat("b", 64), ArchiveSHA256: strings.Repeat("c", 64),
		IssuedAt: now.Unix(), ExpiresAt: now.Add(time.Minute).Unix(), Profile: profile,
	}
	if job != "" {
		c.StageJobID = job
		c.StageReviewSHA256 = strings.Repeat("f", 64)
	}
	const id = "accepted"
	verifier, replacement := strings.Repeat("d", 64), strings.Repeat("e", 64)
	if err := s.ReserveScopedStageArchive(ctx, id, now, c.Scope); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishStageArchive(ctx, id, c.ArchiveSHA256, now); err != nil {
		t.Fatal(err)
	}
	if err := s.IssueRecoveryChallenge(ctx, id, verifier, c, now); err != nil {
		t.Fatal(err)
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	r, err := rescueproof.Sign(c, key, now)
	if err != nil {
		t.Fatal(err)
	}
	reopen := func() {
		t.Helper()
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		opened, err := Open(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		s = opened
	}
	reopen()
	other := c
	if profile == "" {
		other.Profile = rescueproof.ProfileWithoutCrowdSec
	} else {
		other.Profile = ""
	}
	got, err := s.PendingRecoveryChallenge(ctx, id, verifier, c, now)
	if err != nil || got != c {
		t.Fatalf("active challenge did not survive restart: %v", err)
	}
	if _, err := s.PendingRecoveryChallenge(ctx, id, verifier, other, now); !errors.Is(err, ErrRecoveryChallengeChanged) {
		t.Fatalf("another profile could read the challenge: %v", err)
	}
	if _, err := s.PendingRecoveryChallenge(ctx, id, replacement, c, now); !errors.Is(err, ErrRecoveryChallengeChanged) {
		t.Fatalf("another verifier could read the challenge: %v", err)
	}
	if _, err := s.PendingRecoveryChallenge(ctx, id, verifier, c, time.Unix(c.ExpiresAt, 0)); !errors.Is(err, ErrRecoveryChallengeChanged) {
		t.Fatalf("an expired challenge could be resumed: %v", err)
	}
	differentJob := c
	if job == "" {
		differentJob.StageJobID, differentJob.StageReviewSHA256 = "made-up-job", strings.Repeat("e", 64)
	} else {
		differentJob.StageJobID, differentJob.StageReviewSHA256 = "", ""
	}
	wrongJob, err := rescueproof.Sign(differentJob, key, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.IssueRecoveryChallenge(ctx, id, verifier, differentJob, now); !errors.Is(err, ErrRecoveryChallengeChanged) {
		t.Fatalf("different binding overwrote an existing challenge: %v", err)
	}
	if err := s.RecordRecoveryReceipt(ctx, id, verifier, wrongJob, now); !errors.Is(err, ErrRecoveryChallengeChanged) {
		t.Fatalf("different binding consumed matching challenge: %v", err)
	}
	if job != "" {
		for _, mutation := range []func(*rescueproof.Challenge){
			func(c *rescueproof.Challenge) { c.StageJobID = "swapped-job" },
			func(c *rescueproof.Challenge) { c.StageReviewSHA256 = strings.Repeat("0", 64) },
		} {
			otherStage := c
			mutation(&otherStage)
			receipt, err := rescueproof.Sign(otherStage, key, now)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.RecordRecoveryReceipt(ctx, id, verifier, receipt, now); !errors.Is(err, ErrRecoveryChallengeChanged) {
				t.Fatalf("swapped job or review consumed approved challenge: %v", err)
			}
		}
	}
	foreign, err := rescueproof.Sign(other, key, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RecordRecoveryReceipt(ctx, id, verifier, foreign, now); !errors.Is(err, ErrRecoveryChallengeChanged) {
		t.Fatalf("cross-profile signed evidence consumed the pending challenge: %v", err)
	}
	if err := s.RecordRecoveryReceipt(ctx, id, replacement, r, now); !errors.Is(err, ErrRecoveryChallengeChanged) {
		t.Fatalf("replacement verifier used the old challenge: %v", err)
	}
	if err := s.RecordRecoveryReceipt(ctx, id, verifier, r, time.Unix(c.ExpiresAt, 0)); !errors.Is(err, ErrRecoveryChallengeChanged) {
		t.Fatalf("accepted expiration: %v", err)
	}
	if err := s.RecordRecoveryReceipt(ctx, id, verifier, r, now); err != nil {
		t.Fatal(err)
	}
	reopen()
	if _, err := s.PendingRecoveryChallenge(ctx, id, verifier, c, now); !errors.Is(err, ErrRecoveryChallengeChanged) {
		t.Fatalf("a consumed challenge could be resumed: %v", err)
	}
	var fingerprint, stored string
	if err := s.db.QueryRowContext(ctx, "SELECT verifier, receipt FROM latest_recovery_receipt WHERE stage_id = ?", id).Scan(&fingerprint, &stored); err != nil {
		t.Fatal(err)
	}
	if fingerprint != verifier || !strings.Contains(stored, r.Signature) {
		t.Fatal("accepted evidence did not survive restart")
	}
	if err := s.RecordRecoveryReceipt(ctx, id, verifier, r, now); !errors.Is(err, ErrRecoveryChallengeChanged) {
		t.Fatalf("used receipt replayed after restart: %v", err)
	}
}
