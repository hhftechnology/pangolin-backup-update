//go:build linux

package controller

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/hostcheck"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

// moveHostAnswer acts as a ready host that answers the prerequisite probe and
// the two access scripts. readOK and checkOK switch each script's result.
// lastProofNonce is the newest nonce a fake destination received for the
// public address proof. stubProofAnswers makes the public address answer it.
var lastProofNonce atomic.Value

func stubProofAnswers(t *testing.T) {
	t.Helper()
	previous := answerProof
	answerProof = proofAnswer
	t.Cleanup(func() { answerProof = previous })
}

func proofAnswer(context.Context, string) string {
	nonce, _ := lastProofNonce.Load().(string)
	if nonce == "" {
		return ""
	}
	return "pabu-proof " + nonce
}

func moveHostAnswer(facts string, readOK, checkOK bool) func(string, io.Reader, io.Writer) uint32 {
	return func(cmd string, in io.Reader, out io.Writer) uint32 {
		switch {
		case strings.Contains(cmd, "sys.stdin.read(16)"):
			// This fake's peer read can't reach the destination, so only the
			// listener's own report makes the proof independent.
			_, _ = io.Copy(io.Discard, in)
			return 1
		case strings.Contains(cmd, "pabu-proof"):
			b, err := io.ReadAll(in)
			if err != nil {
				return 1
			}
			words := strings.Fields(string(b))
			if len(words) != 2 || words[0] != "9.9.9.9" {
				return 2
			}
			lastProofNonce.Store(words[1])
			_, _ = io.WriteString(out, "outside\n")
			return 0
		case cmd == hostcheck.Command():
			_, _ = io.WriteString(out, facts)
			return 0
		case strings.Contains(cmd, "pwd.getpwuid(s.st_uid)"):
			if !readOK {
				return 1
			}
			_ = json.NewEncoder(out).Encode(testAccess)
			return 0
		case strings.Contains(cmd, "SUDO_USER"):
			_, _ = io.Copy(io.Discard, in)
			if !checkOK {
				return 1
			}
			return 0
		}
		return 1
	}
}

func TestReviewMoveAccess(t *testing.T) {
	destinationFacts := strings.Replace(readyHostFacts, "stack=present", "stack=absent", 1)
	type result struct {
		code int
		body string
	}
	run := func(t *testing.T, src, dst *fakeSSH, mutate func(*movePlan, *inventoryEndpoints, *moveReview)) (result, *inventoryEndpoints) {
		t.Helper()
		host := func(s *fakeSSH, id int64) state.Host {
			return state.Host{ID: id, Revision: 1, IP: s.addr.Addr().String(), SSHPort: s.addr.Port(), SSHUser: "pabu", HostKeyFingerprint: s.fingerprint}
		}
		review := moveReview{revision: 1, digest: "digest"}
		e := &inventoryEndpoints{jobs: &operationHistory{}}
		e.jobs.review = review
		plan := movePlan{src: host(src, 1), dst: host(dst, 2), dstIP: "9.9.9.9", answer: proofAnswer, current: func(context.Context) bool { return true }}
		if mutate != nil {
			mutate(&plan, e, &review)
		}
		w := httptest.NewRecorder()
		e.reviewMoveAccess(w, httptest.NewRequest(http.MethodPost, "/", nil), plan, review, src.signer, dst.signer)
		return result{w.Code, w.Body.String()}, e
	}

	t.Run("ready", func(t *testing.T) {
		src := newFakeSSH(t, moveHostAnswer(readyHostFacts, true, true))
		dst := newFakeSSH(t, moveHostAnswer(destinationFacts, true, true))
		got, e := run(t, src, dst, nil)
		var access moveAccess
		if got.code != http.StatusOK || json.Unmarshal([]byte(got.body), &access) != nil || access != testAccess {
			t.Fatalf("got %d %s", got.code, got.body)
		}
		if e.jobs.review.access != testAccess {
			t.Fatal("confirmed access was not kept with the review")
		}
	})
	t.Run("source unreachable", func(t *testing.T) {
		src := newFakeSSH(t, moveHostAnswer(readyHostFacts, true, true))
		dst := newFakeSSH(t, moveHostAnswer(destinationFacts, true, true))
		got, _ := run(t, src, dst, func(p *movePlan, _ *inventoryEndpoints, _ *moveReview) { p.src.HostKeyFingerprint = "SHA256:other" })
		if got.code != http.StatusConflict || !strings.Contains(got.body, "source SSH login") {
			t.Fatalf("got %d %s", got.code, got.body)
		}
	})
	t.Run("destination unreachable", func(t *testing.T) {
		src := newFakeSSH(t, moveHostAnswer(readyHostFacts, true, true))
		dst := newFakeSSH(t, moveHostAnswer(destinationFacts, true, true))
		got, _ := run(t, src, dst, func(p *movePlan, _ *inventoryEndpoints, _ *moveReview) { p.dst.HostKeyFingerprint = "SHA256:other" })
		if got.code != http.StatusConflict || !strings.Contains(got.body, "destination SSH login") {
			t.Fatalf("got %d %s", got.code, got.body)
		}
	})
	t.Run("missing prerequisites", func(t *testing.T) {
		src := newFakeSSH(t, moveHostAnswer(strings.Replace(readyHostFacts, "gnu_tar=ok", "gnu_tar=missing", 1), true, true))
		dst := newFakeSSH(t, moveHostAnswer(destinationFacts, true, true))
		got, _ := run(t, src, dst, nil)
		if got.code != http.StatusConflict || !strings.Contains(got.body, "Source") {
			t.Fatalf("got %d %s", got.code, got.body)
		}
	})
	t.Run("destination access refused", func(t *testing.T) {
		src := newFakeSSH(t, moveHostAnswer(readyHostFacts, true, true))
		dst := newFakeSSH(t, moveHostAnswer(destinationFacts, true, false))
		got, _ := run(t, src, dst, nil)
		if got.code != http.StatusConflict || !strings.Contains(got.body, "non-interactive sudo") {
			t.Fatalf("got %d %s", got.code, got.body)
		}
	})
	t.Run("source access unreadable", func(t *testing.T) {
		src := newFakeSSH(t, moveHostAnswer(readyHostFacts, false, true))
		dst := newFakeSSH(t, moveHostAnswer(destinationFacts, true, true))
		got, _ := run(t, src, dst, nil)
		if got.code != http.StatusConflict || !strings.Contains(got.body, "non-interactive sudo") {
			t.Fatalf("got %d %s", got.code, got.body)
		}
	})
	t.Run("evidence changed", func(t *testing.T) {
		src := newFakeSSH(t, moveHostAnswer(readyHostFacts, true, true))
		dst := newFakeSSH(t, moveHostAnswer(destinationFacts, true, true))
		got, _ := run(t, src, dst, func(p *movePlan, _ *inventoryEndpoints, _ *moveReview) {
			p.current = func(context.Context) bool { return false }
		})
		if got.code != http.StatusConflict || !strings.Contains(got.body, "evidence changed") {
			t.Fatalf("got %d %s", got.code, got.body)
		}
	})
	t.Run("review replaced", func(t *testing.T) {
		src := newFakeSSH(t, moveHostAnswer(readyHostFacts, true, true))
		dst := newFakeSSH(t, moveHostAnswer(destinationFacts, true, true))
		got, e := run(t, src, dst, func(_ *movePlan, e *inventoryEndpoints, _ *moveReview) { e.jobs.review.digest = "newer" })
		if got.code != http.StatusConflict || !strings.Contains(got.body, "review changed") || e.jobs.review.access != (moveAccess{}) {
			t.Fatalf("got %d %s", got.code, got.body)
		}
	})
}
