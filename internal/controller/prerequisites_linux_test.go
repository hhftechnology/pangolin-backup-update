package controller

import (
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/hostcheck"
)

func TestPrerequisiteOutputLimit(t *testing.T) {
	b := &boundedBuffer{limit: 6}
	if n, err := io.WriteString(b, "done=1"); n != 6 || err != nil {
		t.Fatal(n, err)
	}
	if n, err := io.Copy(b, strings.NewReader("unexpected")); n != 0 || err == nil {
		t.Fatal("SSH output limit bypassed")
	}
}

func TestHistoryCanReopenFullPrerequisiteList(t *testing.T) {
	h, err := openHistory(filepath.Join(t.TempDir(), "history"))
	if err != nil {
		t.Fatal(err)
	}
	result := hostcheck.Evaluate(hostcheck.Facts{"os_id": "debian", "docker": "missing", "sudo": "password"}, strings.Repeat("a", 32))
	h.Checks = map[int64]hostCheckRecord{}
	for i := int64(1); i <= maxHostChecks; i++ {
		h.Checks[i] = hostCheckRecord{HostID: i, Revision: 1, CheckedAt: time.Unix(i, 0), Result: result}
	}
	h.recordCheck(hostCheckRecord{HostID: maxHostChecks + 1, Revision: 1, CheckedAt: time.Now(), Result: result})
	latest, err := openHistory(h.path)
	if err != nil {
		t.Fatal(err)
	}
	if len(latest.checks()) != maxHostChecks || latest.check(1) != nil || latest.check(maxHostChecks+1) == nil {
		t.Fatal("eviction lost current reports")
	}
}

func TestMoveRechecksDestinationToolsAfterConfirmation(t *testing.T) {
	f := newMigrationFlow(t)
	src := newFakeSSH(t, moveHostAnswer(readyHostFacts, true, true))
	facts := strings.Replace(readyHostFacts, "stack=present", "stack=absent", 1)
	dst := newFakeSSH(t, moveHostAnswer(facts, true, true))
	redirectMoves(t, map[string]*fakeSSH{f.src.IP: src, f.dst.IP: dst})
	stubMoveDNS(t, "match", nil)
	body := map[string]any{"planSha256": f.gate(t).PlanSHA256, "dashboard": f.dashboard, "sourceKey": src.clientPEM, "destinationKey": dst.clientPEM}
	if w := f.post(t, "/preflight", body); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	changed := newFakeSSH(t, moveHostAnswer(strings.Replace(facts, "tools=ok", "tools=missing", 1), true, true))
	redirectMoves(t, map[string]*fakeSSH{f.src.IP: src, f.dst.IP: changed})
	body["destinationKey"] = changed.clientPEM
	body["confirmation"], body["confirmedAccess"], body["token"] = "MOVE "+f.dst.IP, testAccess, "fixture"
	if w := f.post(t, "", body); w.Code != 202 {
		t.Fatal(w.Code, w.Body)
	}
	if s := waitForMove(t, f); s.Outcome != "unchanged" || !strings.Contains(s.Stage, "prerequisites") {
		t.Fatalf("unexpected status %+v", s)
	}
	latest := f.e.jobs.check(f.dst.ID)
	if latest == nil || !strings.Contains(strings.Join(latest.Result.Missing(hostcheck.MigrationDestination), ","), "coreutils") {
		t.Fatal("missing destination tools not recorded")
	}
}
