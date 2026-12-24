package notices

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func TestFailedBackupNotificationsCarryOnlyTheReasonCode(t *testing.T) {
	for _, preset := range []string{"standard", "slack", "discord", "ntfy", "healthchecks"} {
		w := Webhook{preset: preset}
		for _, c := range []struct {
			entry state.Entry
			want  string
		}{
			{state.Entry{ID: 1, At: "2026-12-24T17:11:00Z", Action: "scheduled_backup_unconfirmed", Subject: "stack_files"}, "stack_files"},
			{state.Entry{ID: 2, At: "2026-12-24T17:11:00Z", Action: "backup_unconfirmed", Subject: "timeout"}, "timeout"},
			// Any other subject is local context and stays out.
			{state.Entry{ID: 3, At: "2026-12-24T17:11:00Z", Action: "backup_unconfirmed", Subject: "/opt/pangolin secret"}, ""},
			{state.Entry{ID: 4, At: "2026-12-24T17:11:00Z", Action: "backup_sealed", Subject: "timeout"}, ""},
		} {
			body, err := w.encodePayload(c.entry)
			if err != nil || !json.Valid(body) {
				t.Fatalf("%s: %s %v", preset, body, err)
			}
			text := string(body)
			if strings.Contains(text, "secret") || strings.Contains(text, "/opt/pangolin") {
				t.Fatalf("%s leaked a subject: %s", preset, text)
			}
			if c.want != "" && !strings.Contains(text, c.want) {
				t.Fatalf("%s lost the reason %q: %s", preset, c.want, text)
			}
			if c.want == "" && strings.Contains(text, "reason") {
				t.Fatalf("%s added a reason: %s", preset, text)
			}
		}
	}
}
