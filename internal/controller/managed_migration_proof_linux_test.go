//go:build linux

package controller

import (
	"context"
	"io"
	"net"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/migration"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func proofPlan(dst *fakeMoveHost) movePlan {
	p := movePlan{src: state.Host{IP: "10.0.0.1"}, dst: state.Host{IP: "10.0.0.2"}, srcIP: "1.1.1.1", dstIP: "9.9.9.9", records: []state.Domain{{ID: 1}},
		current: func(context.Context) bool { return true }}
	p.checks.Routes = []moveRoute{{Hostname: "app.example.org"}}
	p.access, p.dst.SSHUser = testAccess, testAccess.SSHUser
	p.marker = func(context.Context, migration.StagedHTTPSCheck) error { return nil }
	withProofs(&p, dst)
	return p
}

// Nothing stops, and DNS is never touched, unless the destination's public
// address answers the nonce sent to it over SSH and the source's public
// address goes quiet once the source stops.
func TestMoveProvesAddressesBeforeChanges(t *testing.T) {
	for name, tc := range map[string]struct {
		change  func(*movePlan, *fakeMoveHost)
		outcome string
		stopped bool
	}{
		"listener fails": {func(_ *movePlan, dst *fakeMoveHost) { dst.fail = proveServiceAddress }, "unchanged", false},
		"another machine answers": {func(p *movePlan, _ *fakeMoveHost) {
			p.answer = func(context.Context, string) string { return "pabu-proof " + strings.Repeat("0", 64) }
		}, "unchanged", false},
		"nothing answers":  {func(p *movePlan, _ *fakeMoveHost) { p.answer = func(context.Context, string) string { return "" } }, "unchanged", false},
		"no proof reader":  {func(p *movePlan, _ *fakeMoveHost) { p.answer = nil }, "unchanged", false},
		"source answers":   {func(p *movePlan, _ *fakeMoveHost) { p.listening = func(context.Context, string) bool { return true } }, "restored", true},
		"no source check":  {func(p *movePlan, _ *fakeMoveHost) { p.listening = nil }, "restored", true},
		"proved and quiet": {nil, "complete", true},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				src, dst, dns := &fakeMoveHost{}, &fakeMoveHost{}, &fakeMoveProvider{}
				p := proofPlan(dst)
				if tc.change != nil {
					tc.change(&p, dst)
				}
				var result moveStatus
				executeMove(t.Context(), p, src, dst, dns, func(string) bool { return true }, func(s moveStatus) { result = s })
				if result.Outcome != tc.outcome || slices.Contains(src.callLog(), stopSource) != tc.stopped {
					t.Fatalf("%+v source calls %d", result, len(src.callLog()))
				}
				if tc.outcome != "complete" && dns.changes != 0 {
					t.Fatal("changed DNS without both proofs")
				}
				if tc.outcome == "restored" && !slices.Contains(src.callLog(), restartSource) {
					t.Fatal("did not restart the source after it kept answering")
				}
			})
		})
	}
}

// The source counts as quiet once its address stops accepting connections
// within the wait.
func TestSourceWentDarkWaitsForShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		calls := 0
		p := movePlan{srcIP: "1.1.1.1", listening: func(context.Context, string) bool { calls++; return calls < 4 }}
		if !p.sourceWentDark(t.Context()) || calls != 4 {
			t.Fatalf("calls %d", calls)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		p.listening = func(context.Context, string) bool { return true }
		if p.sourceWentDark(ctx) {
			t.Fatal("cancelled wait reported quiet")
		}
	})
}

// The real reader reads one bounded line from the address, and the real
// listener check sees whether anything accepts connections.
func TestProofNetworkReaders(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_, _ = io.WriteString(c, "pabu-proof abc\n"+strings.Repeat("x", 512))
			_ = c.Close()
		}
	}()
	addr := l.Addr().String()
	if got := readProofAt(t.Context(), addr); got != "pabu-proof abc" {
		t.Fatalf("read %q", got)
	}
	if !listeningAt(t.Context(), addr) {
		t.Fatal("listener not seen")
	}
	_ = l.Close()
	if readProofAt(t.Context(), addr) != "" || listeningAt(t.Context(), addr) {
		t.Fatal("closed listener still answered")
	}

	long, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = long.Close() }()
	go func() {
		c, err := long.Accept()
		if err != nil {
			return
		}
		_, _ = io.WriteString(c, strings.Repeat("y", 512))
		time.Sleep(time.Second)
		_ = c.Close()
	}()
	if got := readProofAt(t.Context(), long.Addr().String()); got != "" {
		t.Fatalf("unbounded line read as %q", got)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if readProof(ctx, "127.0.0.1") != "" || serviceListening(ctx, "127.0.0.1") {
		t.Fatal("cancelled check answered")
	}
}

// Destination access review fails, with the address named, when the
// destination's public IPv4 does not answer.
func TestPreflightNeedsDestinationProof(t *testing.T) {
	f := newMigrationFlow(t, true)
	destinationFacts := strings.Replace(readyHostFacts, "stack=present", "stack=absent", 1)
	source := newFakeSSH(t, moveHostAnswer(readyHostFacts, true, true))
	destination := newFakeSSH(t, moveHostAnswer(destinationFacts, true, true))
	redirectMoves(t, map[string]*fakeSSH{"10.0.0.1": source, "10.0.0.2": destination})
	answerProof = func(context.Context, string) string { return "" }
	gate := f.gate(t)
	w := f.post(t, "/preflight", map[string]any{"planSha256": gate.PlanSHA256, "dashboard": f.dashboard, "sourceKey": source.clientPEM, "destinationKey": destination.clientPEM})
	if w.Code != 409 || !strings.Contains(w.Body.String(), "9.9.9.9 did not answer") {
		t.Fatalf("preflight returned %d %s", w.Code, w.Body.String())
	}
}

// F13: a nonce read only by the destination itself proves the host owns the
// address, not that anything else reaches it. The proof is independent only
// when the destination saw an outside reader or the source read it too.
func TestDestinationProofNeedsAnIndependentReader(t *testing.T) {
	wrongPeer := &fakeMoveHost{nonce: strings.Repeat("0", 64)}
	for name, tc := range map[string]struct {
		local bool
		peer  func(dst *fakeMoveHost) *fakeMoveHost
		want  proofResult
	}{
		"outside reader":             {local: false, want: proofIndependent},
		"local, source reads it":     {local: true, peer: func(dst *fakeMoveHost) *fakeMoveHost { return dst }, want: proofIndependent},
		"local, source can't reach":  {local: true, want: proofLocalOnly},
		"local, source reads others": {local: true, peer: func(*fakeMoveHost) *fakeMoveHost { return wrongPeer }, want: proofLocalOnly},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				dst := &fakeMoveHost{local: tc.local, hold: 20 * time.Second}
				src := &fakeMoveHost{}
				if tc.peer != nil {
					src.peerOf = tc.peer(dst)
				}
				p := proofPlan(dst)
				if got := p.proveDestination(t.Context(), src, dst); got != tc.want {
					t.Fatalf("proof %v, want %v", got, tc.want)
				}
			})
		})
	}
}

// A move whose destination proof is local only stops before anything stops,
// says why, and never touches DNS.
func TestMoveStopsOnALocalOnlyProof(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src, dst, dns := &fakeMoveHost{}, &fakeMoveHost{local: true, hold: 20 * time.Second}, &fakeMoveProvider{}
		p := proofPlan(dst)
		var stages []string
		var result moveStatus
		executeMove(t.Context(), p, src, dst, dns, func(string) bool { return true }, func(s moveStatus) {
			stages = append(stages, s.Stage)
			result = s
		})
		if result.Outcome != "unchanged" || result.Stage != localProofStage || slices.Contains(src.callLog(), stopSource) || dns.changes != 0 {
			t.Fatalf("%+v stages %q", result, stages)
		}
		if !slices.Contains(src.callLog(), readPeerProof) {
			t.Fatal("never asked the source to read the nonce")
		}
	})
}

// slowPeerHost is a source whose read of the destination's nonce ends only
// when released.
type slowPeerHost struct {
	*fakeMoveHost
	release chan struct{}
	ended   chan struct{}
}

func (h slowPeerHost) run(cmd string, in io.Reader, out io.Writer) error {
	if cmd != readPeerProof {
		return h.fakeMoveHost.run(cmd, in, out)
	}
	<-h.release
	close(h.ended)
	return io.ErrUnexpectedEOF
}

// An outside read proves the address, but the proof still waits for the
// source's own read to end, so it never overlaps the move's next steps on the
// source. A read that never ends fails the proof once the cleanup wait runs
// out.
func TestProofWaitsForTheSourceRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dst := &fakeMoveHost{hold: 20 * time.Second}
		src := slowPeerHost{fakeMoveHost: &fakeMoveHost{}, release: make(chan struct{}), ended: make(chan struct{})}
		p := proofPlan(dst)
		go func() {
			time.Sleep(25 * time.Second)
			close(src.release)
		}()
		if got := p.proveDestination(t.Context(), src, dst); got != proofIndependent {
			t.Fatalf("proof %v, want %v", got, proofIndependent)
		}
		select {
		case <-src.ended:
		default:
			t.Fatal("proof returned while the source was still reading")
		}
	})
	synctest.Test(t, func(t *testing.T) {
		dst := &fakeMoveHost{hold: 20 * time.Second}
		src := slowPeerHost{fakeMoveHost: &fakeMoveHost{}, release: make(chan struct{}), ended: make(chan struct{})}
		p := proofPlan(dst)
		start := time.Now()
		got := p.proveDestination(t.Context(), src, dst)
		took := time.Since(start)
		close(src.release)
		<-src.ended
		if got != proofFailed || took < proofCleanup || took > proofCleanup+time.Second {
			t.Fatalf("proof %v after %v", got, took)
		}
	})
}

// The listener is told which address to count outside readers on: the
// selected destination IPv4, ahead of the nonce.
func TestProofNamesTheSelectedAddress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dst := &fakeMoveHost{hold: 20 * time.Second}
		p := proofPlan(dst)
		if got := p.proveDestination(t.Context(), &fakeMoveHost{}, dst); got != proofIndependent || dst.proofSelected() != p.dstIP {
			t.Fatalf("proof %v, listener counted %q, want %q", got, dst.proofSelected(), p.dstIP)
		}
	})
}
