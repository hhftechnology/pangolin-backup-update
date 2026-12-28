package notices

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

var updateGolden = flag.Bool("update", false, "rewrite testdata/notifications.golden.json")

// N03: every notified event has fixed text and a next step, completion
// events say whether they succeeded, failed or rolled back, and only
// allowlisted codes are read from a subject.
func TestEveryNotifiedEventHasItsText(t *testing.T) {
	catalog := make([]string, 0, len(noticeCatalog))
	for action := range noticeCatalog {
		catalog = append(catalog, action)
	}
	slices.Sort(catalog)
	if !slices.Equal(catalog, state.NotifyActions()) {
		t.Fatalf("catalog %v, notified events %v", catalog, state.NotifyActions())
	}
	for action, n := range noticeCatalog {
		if n.Title == "" || n.Next == "" {
			t.Errorf("%s has no title or next step", action)
		}
	}
	for code := range backupReasonNext {
		if !state.ValidCaptureFailure(code) {
			t.Errorf("unknown reason %s", code)
		}
	}
	for _, code := range state.CaptureFailures {
		if backupReasonNext[code] == "" {
			t.Errorf("reason %s has no next step", code)
		}
	}
	for name, table := range map[string]map[string]notice{"upgrade": upgradeOutcomes, "move": moveOutcomes} {
		for code, o := range table {
			if !slices.Contains([]string{"succeeded", "failed", "rolled_back", "unknown"}, o.Result) || o.Detail == "" || o.Next == "" {
				t.Errorf("%s outcome %s: %+v", name, code, o)
			}
		}
	}
	for subject, want := range map[string]string{
		"updated 1.28.3": "succeeded", "rolled_back 1.28.3": "rolled_back", "rollback_failed 1.28.3": "failed",
		"unknown after a controller restart": "unknown", "<script> /opt/pangolin": "unknown",
	} {
		if got := describe(state.Entry{Action: "pangolin_upgrade_finished", Subject: subject}); got.Result != want {
			t.Errorf("upgrade %q: %+v", subject, got)
		}
	}
	for subject, want := range map[string]string{
		"complete 3/3 records": "succeeded", "restored 0/3 records": "rolled_back", "check-writers 0/3 records": "failed",
		"interrupted by a controller restart": "unknown", "pangolin.example.com 1/1": "unknown",
	} {
		if got := describe(state.Entry{Action: "migration_finished", Subject: subject}); got.Result != want {
			t.Errorf("move %q: %+v", subject, got)
		}
	}
}

// A size_limit reason can come from any of three limits, and a move that
// stopped at check-destination may never have started the destination, so
// neither notice claims more than the controller knows.
func TestNoticesDoNotOverstateTheCause(t *testing.T) {
	size := describe(state.Entry{Action: "backup_unconfirmed", Subject: "size_limit"}).Next
	for _, want := range []string{"PABU_MAX_ARCHIVE_MB", "1000 files and folders", "64 MiB of database", "over one of its size limits"} {
		if !strings.Contains(size, want) {
			t.Errorf("size_limit next step %q does not name %q", size, want)
		}
	}
	if strings.Contains(size, "larger than the archive size limit") {
		t.Errorf("size_limit next step claims the archive limit: %q", size)
	}
	move := describe(state.Entry{Action: "migration_finished", Subject: "check-destination 0/1 records"})
	if strings.Contains(move.Detail, "after the destination started") || !strings.Contains(move.Detail, "unconfirmed") ||
		!strings.Contains(move.Next, "stop it before restarting the source") {
		t.Errorf("check-destination notice: %+v", move)
	}
}

// The exact payload of every preset for every event and outcome is kept
// in testdata, so a wording or field change is reviewed. Run
// go test ./internal/notices -run Golden -update to rewrite it.
func TestNotificationPayloadsGolden(t *testing.T) {
	type sample struct{ action, subject string }
	var samples []sample
	for _, action := range state.NotifyActions() {
		samples = append(samples, sample{action, "host 7 backups /opt/pangolin pangolin.example.com"})
	}
	for _, reason := range state.CaptureFailures {
		samples = append(samples, sample{"backup_unconfirmed", reason}, sample{"scheduled_backup_unconfirmed", reason})
	}
	for _, code := range sortedKeys(upgradeOutcomes) {
		samples = append(samples, sample{"pangolin_upgrade_finished", code + " 1.28.3"})
	}
	for _, code := range sortedKeys(moveOutcomes) {
		samples = append(samples, sample{"migration_finished", code + " 1/2 records"})
	}
	got := map[string]map[string]json.RawMessage{}
	for _, preset := range []string{"standard", "slack", "discord", "ntfy", "healthchecks"} {
		got[preset] = map[string]json.RawMessage{}
		w := Webhook{preset: preset}
		for i, s := range samples {
			body, err := w.encodePayload(state.Entry{ID: int64(i + 1), At: "2026-12-26T08:00:00Z", Action: s.action, Subject: s.subject})
			if err != nil || !json.Valid(body) {
				t.Fatalf("%s %s: %s %v", preset, s.action, body, err)
			}
			for _, leak := range []string{"/opt", "pangolin.example.com", "host 7", "1/2", "1.28.3"} {
				if strings.Contains(string(body), leak) {
					t.Fatalf("%s %s leaked %q: %s", preset, s.action, leak, body)
				}
			}
			got[preset][s.action+" "+strings.Fields(s.subject)[0]] = body
		}
	}
	encoded, err := json.MarshalIndent(got, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	encoded = append(encoded, '\n')
	path := filepath.Join("testdata", "notifications.golden.json")
	if *updateGolden {
		if err := os.WriteFile(path, encoded, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(want, encoded) {
		t.Fatal("notification payloads changed; review them and run with -update")
	}
}

func sortedKeys(m map[string]notice) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
