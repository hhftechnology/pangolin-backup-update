//go:build linux

package controller

import (
	"context"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/dnsobserve"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

// assistedDNS answers public DNS lookups for the destination: each name
// matches once its round has come.
type assistedDNS struct {
	matchAfter int
	rounds     int
	names      []string
}

func (a *assistedDNS) observe(_ context.Context, name string, ip netip.Addr) (dnsobserve.Observation, error) {
	a.names = append(a.names, name+"="+ip.String())
	if strings.HasPrefix(name, "first") {
		a.rounds++
	}
	if a.matchAfter >= 0 && a.rounds > a.matchAfter {
		return dnsobserve.Observation{Status: "match"}, nil
	}
	return dnsobserve.Observation{Status: "different"}, nil
}

func assistedPlan(dst *fakeMoveHost, dns *assistedDNS) movePlan {
	p := proofPlan(dst)
	p.assisted = true
	p.records = []state.Domain{{ID: 1, Name: "first.example.org"}, {ID: 2, Name: "second.example.org"}}
	p.observe = dns.observe
	return p
}

// An assisted move writes no DNS. It waits, with the source stopped, until
// public DNS shows the proven destination address for every name.
func TestAssistedMoveWaitsForOperatorDNS(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src, dst, provider := &fakeMoveHost{}, &fakeMoveHost{}, &fakeMoveProvider{}
		dns := &assistedDNS{matchAfter: 3}
		p := assistedPlan(dst, dns)
		var reports []moveStatus
		executeMove(t.Context(), p, src, dst, provider, func(string) bool { return true }, func(s moveStatus) { reports = append(reports, s) })
		last := reports[len(reports)-1]
		if last.Outcome != "complete" || last.Running || last.Waiting || last.Changed != 2 || provider.changes != 0 {
			t.Fatalf("%+v provider changes %d", last, provider.changes)
		}
		waited := slices.ContainsFunc(reports, func(s moveStatus) bool { return s.Waiting && strings.Contains(s.Stage, "9.9.9.9") })
		if !waited || !slices.Contains(dns.names, "second.example.org=9.9.9.9") {
			t.Fatalf("never reported the wait: %+v %v", reports, dns.names)
		}
		if slices.Contains(src.callLog(), restartSource) {
			t.Fatal("restarted the source")
		}
	})
}

func TestAssistedMoveEndings(t *testing.T) {
	for name, tc := range map[string]struct {
		matchAfter int
		setup      func(*movePlan, *fakeMoveHost, *fakeMoveHost)
		ready      func(round *int) bool
		outcome    string
		stage      string
	}{
		"wait ends": {matchAfter: -1, outcome: "check-dns", stage: "Finish the DNS change yourself"},
		"destination fails while waiting": {matchAfter: -1, ready: func(round *int) bool { *round++; return *round < 4 },
			outcome: "check-dns", stage: "checks failed while waiting"},
		"destination fails after the change": {matchAfter: 0, ready: func(round *int) bool { *round++; return *round < 3 },
			outcome: "check-dns", stage: "but its checks failed"},
		"source comes back": {matchAfter: -1, setup: func(p *movePlan, src, _ *fakeMoveHost) {
			p.observe = func(context.Context, string, netip.Addr) (dnsobserve.Observation, error) {
				src.setFail(sourceStopped)
				return dnsobserve.Observation{}, context.Canceled
			}
		}, outcome: "check-writers"},
		"operator stops waiting": {matchAfter: -1, setup: func(p *movePlan, _, _ *fakeMoveHost) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			p.waitCtx = ctx
		}, outcome: "check-dns", stage: "Stopped waiting."},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				src, dst, provider := &fakeMoveHost{}, &fakeMoveHost{}, &fakeMoveProvider{}
				p := assistedPlan(dst, &assistedDNS{matchAfter: tc.matchAfter})
				if tc.setup != nil {
					tc.setup(&p, src, dst)
				}
				round := 0
				probe := func(string) bool { return true }
				if tc.ready != nil {
					probe = func(string) bool { return tc.ready(&round) }
				}
				var last moveStatus
				executeMove(t.Context(), p, src, dst, provider, probe, func(s moveStatus) { last = s })
				if last.Outcome != tc.outcome || !strings.Contains(last.Stage, tc.stage) || provider.changes != 0 {
					t.Fatalf("%+v", last)
				}
			})
		})
	}
}

// Without a DNS reader the wait cannot see a change, so it ends at the limit.
func TestAssistedMoveWithoutObserver(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src, dst := &fakeMoveHost{}, &fakeMoveHost{}
		p := assistedPlan(dst, &assistedDNS{})
		p.observe = nil
		var last moveStatus
		start := time.Now()
		executeMove(t.Context(), p, src, dst, &fakeMoveProvider{}, func(string) bool { return true }, func(s moveStatus) { last = s })
		if last.Outcome != "check-dns" || time.Since(start) < assistedWait {
			t.Fatalf("%+v after %v", last, time.Since(start))
		}
	})
}

// Through the API, an assisted move takes no DNS token, accepts records at
// any provider, and its wait can be stopped.
func TestAssistedMoveThroughTheAPI(t *testing.T) {
	f := newMigrationFlowWith(t, flowOptions{private: true, mode: "assisted", provider: "manual"})
	gate := assertDecoded[migrationGate](t, inventoryRequest(t, f.h, "GET", "/rehearsal-draft/migration-gate/1", nil, inventoryOrigin, true), 200)
	if gate.MoveMode != "assisted" || gate.ManagedDashboard == "" {
		t.Fatalf("gate %+v", gate)
	}
	draft, _ := f.e.db.Rehearsal(t.Context())
	f.e.jobs.Lock()
	review := f.e.jobs.review
	f.e.jobs.Unlock()
	plan, ok := f.e.movePlan(t.Context(), draft, review, f.dashboard)
	if !ok || !plan.assisted || plan.observe == nil {
		t.Fatalf("plan %v %+v", ok, plan)
	}
	destinationFacts := strings.Replace(readyHostFacts, "stack=present", "stack=absent", 1)
	source := newFakeSSH(t, moveHostAnswer(readyHostFacts, true, true))
	destination := newFakeSSH(t, moveHostAnswer(destinationFacts, true, true))
	redirectMoves(t, map[string]*fakeSSH{"10.0.0.1": source, "10.0.0.2": destination})
	stubMoveDNS(t, "mismatch", nil)
	keys := map[string]any{"planSha256": gate.PlanSHA256, "dashboard": f.dashboard, "sourceKey": source.clientPEM, "destinationKey": destination.clientPEM}
	if w := f.postAt(t, 1, "/preflight", keys); w.Code != 200 {
		t.Fatalf("preflight returned %d %s", w.Code, w.Body.String())
	}
	keys["confirmation"], keys["confirmedAccess"], keys["token"] = "MOVE 9.9.9.9", testAccess, "cf-token"
	if w := f.postAt(t, 1, "", keys); w.Code != 400 || !strings.Contains(w.Body.String(), "no DNS token") {
		t.Fatalf("assisted move with a token returned %d %s", w.Code, w.Body.String())
	}
	delete(keys, "token")
	if w := f.postAt(t, 1, "", keys); w.Code != 202 || !strings.Contains(w.Body.String(), `"mode":"assisted"`) {
		t.Fatalf("assisted move returned %d %s", w.Code, w.Body.String())
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		s := assertDecoded[moveStatus](t, inventoryRequest(t, f.h, "GET", "/managed-migration/1", nil, "", true), 200)
		if !s.Running && s.Outcome != "" {
			if s.Outcome != "unchanged" || s.Mode != "assisted" {
				t.Fatalf("unexpected result %+v", s)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("move did not finish: %+v", s)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if w := f.postAt(t, 1, "/stop-waiting", map[string]any{}); w.Code != 409 {
		t.Fatalf("stop-waiting with nothing waiting returned %d", w.Code)
	}
	stopped := false
	f.e.jobs.Lock()
	f.e.jobs.Move = moveStatus{Revision: 1, Running: true, Waiting: true, Mode: "assisted"}
	f.e.jobs.stopWaiting = func() { stopped = true }
	f.e.jobs.Unlock()
	if w := f.postAt(t, 1, "/stop-waiting", map[string]any{}); w.Code != 204 || !stopped {
		t.Fatalf("stop-waiting returned %d, stopped %v", w.Code, stopped)
	}
	f.e.settings.readOnly = true
	if w := f.postAt(t, 1, "/stop-waiting", map[string]any{}); w.Code != 403 {
		t.Fatalf("read-only stop-waiting returned %d", w.Code)
	}
}
