package controller

import (
	"net/http"
	"strings"
	"testing"
)

func TestManagedWorkerRequestChecks(t *testing.T) {
	f := newManagedFixture(t, nil)
	rev := f.m.revision
	for name, c := range map[string]struct {
		path  string
		input workerChange
		want  int
	}{
		"bad action":         {"managed/updates", workerChange{Revision: rev, Action: "toggle"}, 400},
		"unknown module":     {"managed/printers", workerChange{Revision: rev, Action: "activate"}, 404},
		"no version":         {"managed/updates", workerChange{Revision: rev, Action: "activate"}, 400},
		"no receiver":        {"managed/notifications", workerChange{Revision: rev, Action: "activate"}, 400},
		"stale revision":     {"managed/updates", workerChange{Revision: rev + 5, Action: "disable"}, 409},
		"bad backup request": {"managed/backups", workerChange{Revision: rev, Action: "activate", HostID: 42}, 400},
	} {
		if rec := f.do("POST", c.path, c.input); rec.Code != c.want {
			t.Errorf("%s: got %d, want %d: %s", name, rec.Code, c.want, rec.Body.String())
		}
	}
	release, ok := beginHostOperation()
	if !ok {
		t.Fatal("host operation already running")
	}
	rec := f.do("POST", "managed/updates", workerChange{Revision: rev, Action: "disable"})
	release()
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), "host operation") {
		t.Fatalf("change during a host operation: %d %s", rec.Code, rec.Body.String())
	}
	// A second writer is refused while one change holds the lock.
	f.m.mu.Lock()
	busy := f.do("POST", "managed/updates", workerChange{Revision: rev, Action: "disable"})
	f.m.mu.Unlock()
	if busy.Code != 409 || !strings.Contains(busy.Body.String(), "busy") {
		t.Fatalf("concurrent change: %d %s", busy.Code, busy.Body.String())
	}
	status := f.call("GET", "managed", nil, http.StatusOK)
	if !strings.Contains(status, `"safety"`) || !strings.Contains(status, `"updates"`) {
		t.Fatalf("status %s", status)
	}
}

func TestManagedWorkerNeedsDraftStorage(t *testing.T) {
	f := newManagedFixture(t, func(o *ManagedOptions) { o.Inventory.NotificationDrafts = nil })
	if rec := f.do("POST", "managed/updates", workerChange{Revision: f.m.revision, Action: "disable"}); rec.Code != 503 {
		t.Fatalf("change without private storage: %d %s", rec.Code, rec.Body.String())
	}
}
