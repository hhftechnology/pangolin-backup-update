//go:build linux

package controller

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// stopCheckHost answers the first few "is the source stopped?" checks and
// then fails one, or hangs on it until released.
type stopCheckHost struct {
	*fakeMoveHost
	mu      sync.Mutex
	okStops int
	hang    chan struct{}
	reached func()
}

func (h *stopCheckHost) run(cmd string, in io.Reader, out io.Writer) error {
	if cmd == sourceStopped {
		h.mu.Lock()
		left := h.okStops
		h.okStops--
		h.mu.Unlock()
		if left <= 0 {
			if h.hang == nil {
				return io.ErrUnexpectedEOF
			}
			h.reached()
			<-h.hang
			return nil
		}
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.fakeMoveHost.run(cmd, in, out)
}

// Before the wait, the source is checked once after the copy and once while
// the destination starts; the wait checks it at the start of each round.
const stopChecksBeforeWait = 2

// When DNS has changed and the destination is healthy but the source no
// longer reads as stopped, the move says so instead of blaming DNS.
func TestAssistedMoveKeepsTheWriterWarning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &stopCheckHost{fakeMoveHost: &fakeMoveHost{}, okStops: stopChecksBeforeWait + 1}
		dst := &fakeMoveHost{}
		p := assistedPlan(dst, &assistedDNS{matchAfter: 0})
		var last moveStatus
		executeMove(t.Context(), p, src, dst, &fakeMoveProvider{}, func(string) bool { return true }, func(s moveStatus) { last = s })
		if last.Outcome != "check-writers" || !strings.Contains(last.Stage, "Stop writes on both hosts") || last.Waiting {
			t.Fatalf("%+v", last)
		}
	})
}

// Stop waiting also ends a host check that never answers, so a stuck SSH
// command cannot keep the move running.
func TestStopWaitingEndsAStuckCheck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		wait, stop := context.WithCancel(t.Context())
		defer stop()
		release := make(chan struct{})
		src := &stopCheckHost{fakeMoveHost: &fakeMoveHost{}, okStops: stopChecksBeforeWait, hang: release, reached: stop}
		dst := &fakeMoveHost{}
		p := assistedPlan(dst, &assistedDNS{matchAfter: -1})
		p.waitCtx = wait
		var last moveStatus
		executeMove(t.Context(), p, src, dst, &fakeMoveProvider{}, func(string) bool { return true }, func(s moveStatus) { last = s })
		close(release)
		if last.Outcome != "check-dns" || !strings.Contains(last.Stage, "Stopped waiting.") || last.Running || last.Waiting {
			t.Fatalf("%+v", last)
		}
	})
}

// A wait that has already ended runs no check at all.
func TestUntilStoppedSkipsAnEndedWait(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	ran := false
	if ok, ended := untilStopped(ctx, func() bool { ran = true; return true }); ok || !ended || ran {
		t.Fatalf("ok %v ended %v ran %v", ok, ended, ran)
	}
	if ok, ended := untilStopped(t.Context(), func() bool { return true }); !ok || ended {
		t.Fatalf("ok %v ended %v", ok, ended)
	}
}

// hungProofHost answers the proof but never reports that the listener ended.
type hungProofHost struct {
	*fakeMoveHost
	release chan struct{}
}

func (h hungProofHost) run(cmd string, in io.Reader, out io.Writer) error {
	err := h.fakeMoveHost.run(cmd, in, out)
	if cmd == proveServiceAddress {
		<-h.release
	}
	return err
}

// After the nonce comes back, the controller waits only a bounded time for
// the destination's listener to exit.
func TestProofDoesNotWaitForeverForTheListener(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dst := &fakeMoveHost{}
		p := proofPlan(dst)
		host := hungProofHost{fakeMoveHost: dst, release: make(chan struct{})}
		start := time.Now()
		ok := p.proveDestination(t.Context(), nil, host)
		took := time.Since(start)
		close(host.release)
		if ok != proofFailed || took < proofCleanup || took > proofCleanup+time.Second {
			t.Fatalf("proved %v after %v", ok, took)
		}
	})
}

// A cancelled move never counts the source as dark, even though a cancelled
// dial reads as nothing listening.
func TestSourceWentDarkRejectsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	p := movePlan{srcIP: "1.1.1.1", listening: func(context.Context, string) bool { return false }}
	if p.sourceWentDark(ctx) {
		t.Fatal("cancelled check reported the source dark")
	}
}

// After a restart no worker resumes the DNS wait, so the saved status must
// not offer Stop waiting.
func TestInterruptedMoveIsNotWaiting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "operations.json")
	data, err := json.Marshal(operationHistory{Move: moveStatus{Revision: 1, Running: true, Waiting: true, Mode: "assisted"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	h, err := openHistory(path)
	if err != nil {
		t.Fatal(err)
	}
	if h.Move.Running || h.Move.Waiting || h.Move.Outcome != "interrupted" {
		t.Fatalf("%+v", h.Move)
	}
}
