//go:build linux

package controller

import (
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/rescueproof"
	"github.com/hhftechnology/pangolin-backup-update/internal/rescuestage"
)

func TestRecoveryChallengeCancelAndReplace(t *testing.T) {
	f := newQuarantineFixture(t, nil, []string{"keeper"}, map[string]bool{"keeper": true})
	const route = "/staged-archives/keeper/recovery-challenge"
	body := map[string]any{"ciphertextSHA256": f.digests["keeper"]}

	if code := inventoryRequest(t, f.h, http.MethodPost, route, body, "https://elsewhere.example.test", true).Code; code != http.StatusForbidden {
		t.Fatalf("cross-origin challenge returned %d", code)
	}
	if code := f.post(t, "/staged-archives/Keeper/recovery-challenge", body); code != http.StatusBadRequest {
		t.Fatalf("bad id returned %d", code)
	}
	if code := f.post(t, route, map[string]any{"ciphertextSHA256": "short"}); code != http.StatusBadRequest {
		t.Fatalf("bad fingerprint returned %d", code)
	}
	first := assertDecoded[rescueproof.Challenge](t, inventoryRequest(t, f.h, http.MethodPost, route, body, inventoryOrigin, true), http.StatusCreated)
	// Asking again returns the same open challenge.
	again := assertDecoded[rescueproof.Challenge](t, inventoryRequest(t, f.h, http.MethodPost, route, body, inventoryOrigin, true), http.StatusOK)
	if again.Nonce != first.Nonce {
		t.Fatal("open challenge was not reused")
	}
	replaced := assertDecoded[rescueproof.Challenge](t, inventoryRequest(t, f.h, http.MethodPost, route,
		map[string]any{"ciphertextSHA256": f.digests["keeper"], "replace": true}, inventoryOrigin, true), http.StatusCreated)
	if replaced.Nonce == first.Nonce {
		t.Fatal("replace kept the old challenge")
	}

	if code := inventoryRequest(t, f.h, http.MethodDelete, route, nil, "https://elsewhere.example.test", true).Code; code != http.StatusForbidden {
		t.Fatalf("cross-origin cancel returned %d", code)
	}
	if code := inventoryRequest(t, f.h, http.MethodDelete, route, `{"x":1}`, inventoryOrigin, true).Code; code != http.StatusBadRequest {
		t.Fatalf("cancel with a body returned %d", code)
	}
	cancelled := assertDecoded[map[string]bool](t, inventoryRequest(t, f.h, http.MethodDelete, route, nil, inventoryOrigin, true), http.StatusOK)
	if !cancelled["cancelled"] {
		t.Fatal("cancel not confirmed")
	}
	if code := inventoryRequest(t, f.h, http.MethodDelete, route, nil, inventoryOrigin, true).Code; code != http.StatusOK {
		t.Fatalf("repeated cancel returned %d", code)
	}
	// A receipt for the cancelled challenge is refused.
	proof, err := rescueproof.Sign(replaced, f.private, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if code := f.post(t, "/staged-archives/keeper/recovery-receipt", proof); code != http.StatusConflict {
		t.Fatalf("receipt for cancelled challenge returned %d", code)
	}
	fresh := assertDecoded[rescueproof.Challenge](t, inventoryRequest(t, f.h, http.MethodPost, route, body, inventoryOrigin, true), http.StatusCreated)
	proof, err = rescueproof.Sign(fresh, f.private, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.opts.VaultDirectory+"/keeper.age", []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if code := f.post(t, "/staged-archives/keeper/recovery-receipt", proof); code != http.StatusConflict {
		t.Fatalf("receipt for a changed vault copy returned %d", code)
	}
	f.e.archive.slot <- struct{}{}
	if code := f.post(t, "/staged-archives/keeper/recovery-receipt", proof); code != http.StatusConflict {
		t.Fatalf("busy receipt returned %d", code)
	}
	<-f.e.archive.slot
	tampered := proof
	tampered.Challenge.Scope = strings.Repeat("0", 64)
	if code := f.post(t, "/staged-archives/keeper/recovery-receipt", tampered); code != http.StatusConflict {
		t.Fatalf("out-of-scope receipt returned %d", code)
	}
}

func TestStageBoundRecoveryChallenge(t *testing.T) {
	stage := map[string]any{"stageJobId": "job-1", "stageReviewSha256": strings.Repeat("c", 64)}
	request := func(digest string) map[string]any {
		body := map[string]any{"ciphertextSHA256": digest}
		for k, v := range stage {
			body[k] = v
		}
		return body
	}
	const route = "/staged-archives/keeper/recovery-challenge"

	plain := newQuarantineFixture(t, nil, []string{"keeper"}, map[string]bool{"keeper": true})
	if code := plain.post(t, route, request(plain.digests["keeper"])); code != http.StatusConflict {
		t.Fatalf("stage-bound challenge without a worker returned %d", code)
	}
	if code := plain.post(t, route, map[string]any{"ciphertextSHA256": plain.digests["keeper"], "stageJobId": "Bad Job"}); code != http.StatusBadRequest {
		t.Fatalf("malformed stage binding returned %d", code)
	}

	var mailbox string
	f := newQuarantineFixture(t, func(o *StageArchiveOptions) {
		mailbox = t.TempDir()
		if err := os.Chmod(mailbox, 0700); err != nil {
			t.Fatal(err)
		}
		o.RescueMailbox = mailbox
	}, []string{"keeper"}, map[string]bool{"keeper": true})
	if code := f.post(t, route, request(strings.Repeat("d", 64))); code != http.StatusConflict {
		t.Fatalf("stage-bound challenge for another fingerprint returned %d", code)
	}
	var prepared atomic.Bool
	prepared.Store(true)
	fakeWorker(t, mailbox, func(req rescuestage.Request) rescuestage.Response {
		review := rescuestage.Review{JobID: req.JobID, BackupID: req.BackupID, CiphertextSHA256: req.CiphertextSHA256,
			DestinationID: "dest-01", Profile: req.Profile, ReviewSHA256: req.ReviewSHA256}
		outcome := &rescuestage.Outcome{Review: review, State: "prepared", At: time.Now().UTC()}
		if !prepared.Load() {
			outcome.State = "failed"
		}
		return rescuestage.Response{Outcome: outcome}
	})
	c := assertDecoded[rescueproof.Challenge](t, inventoryRequest(t, f.h, http.MethodPost, route, request(f.digests["keeper"]), inventoryOrigin, true), http.StatusCreated)
	if c.StageJobID != "job-1" || !c.StageBound() {
		t.Fatalf("challenge lost its stage binding: %+v", c)
	}
	prepared.Store(false)
	if code := f.post(t, route, map[string]any{"ciphertextSHA256": f.digests["keeper"], "stageJobId": "job-2", "stageReviewSha256": strings.Repeat("c", 64), "replace": true}); code != http.StatusConflict {
		t.Fatalf("challenge for an unprepared job returned %d", code)
	}
}
