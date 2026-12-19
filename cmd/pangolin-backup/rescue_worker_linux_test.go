package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/rescuestage"
)

// The worker tells the controller why a staging request was held using a
// fixed reason, never the raw error text.
func TestClassifyRescueError(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{nil, ""},
		{fmt.Errorf("stage: %w", context.DeadlineExceeded), rescuestage.ReasonTimedOut},
		{errors.New("enrolled profile differs"), rescuestage.ReasonProfileMismatch},
		{errors.New("job ID already used"), rescuestage.ReasonJobOccupied},
		{errors.New("destination occupied"), rescuestage.ReasonJobOccupied},
		{errors.New("the stage review does not match"), rescuestage.ReasonReviewMismatch},
		{errors.New("there is no confirmed staging outcome"), rescuestage.ReasonOutcomeMissing},
		{errors.New("archive does not match the reviewed fingerprint"), rescuestage.ReasonCiphertextMismatch},
		{errors.New("archive too large"), rescuestage.ReasonCiphertextMismatch},
		{errors.New("recovery identity unreadable"), rescuestage.ReasonIdentityUnavailable},
		{errors.New("disk full"), rescuestage.ReasonExecutionFailed},
	} {
		if got := classifyRescueError(c.err); got != c.want {
			t.Errorf("%v: got %q, want %q", c.err, got, c.want)
		}
	}
}

func TestRescueWorkerRefusesExposedMailboxes(t *testing.T) {
	root := t.TempDir()
	e := rescueEnrollment{DestinationID: "recovery-test", Profile: "without-crowdsec", Vault: filepath.Join(root, "vault"),
		RestoreRoot: filepath.Join(root, "recovery"), JournalRoot: filepath.Join(root, "journal"), IdentityFile: filepath.Join(root, "keys", "identity")}
	for _, dir := range []string{e.Vault, e.RestoreRoot, e.JournalRoot, filepath.Join(root, "keys"), filepath.Join(root, "open")} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(root, "open"), 0755); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	enrollment := filepath.Join(root, "enrollment.json")
	if err := os.WriteFile(enrollment, data, 0600); err != nil {
		t.Fatal(err)
	}
	broken := filepath.Join(root, "broken.json")
	if err := os.WriteFile(broken, []byte(`{"profile":"other"}`), 0600); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		args []string
		want string
	}{
		"no mailbox":         {[]string{"--enrollment", enrollment}, "use serve-enrolled-rescue"},
		"relative mailbox":   {[]string{"--enrollment", enrollment, "--mailbox", "mailbox"}, "use serve-enrolled-rescue"},
		"broken enrollment":  {[]string{"--enrollment", broken, "--mailbox", filepath.Join(root, "mailbox")}, "invalid rescue enrollment"},
		"mailbox in vault":   {[]string{"--enrollment", enrollment, "--mailbox", filepath.Join(e.Vault, "mailbox")}, "must not expose the vault"},
		"mailbox over vault": {[]string{"--enrollment", enrollment, "--mailbox", root}, "must not expose the vault"},
		"mailbox over keys":  {[]string{"--enrollment", enrollment, "--mailbox", filepath.Join(root, "keys")}, "recovery configuration or keys"},
		"shared mailbox":     {[]string{"--enrollment", enrollment, "--mailbox", filepath.Join(root, "open")}, "canonical private 0700 mailbox"},
		"missing mailbox":    {[]string{"--enrollment", enrollment, "--mailbox", filepath.Join(root, "absent")}, "canonical private 0700 mailbox"},
	} {
		if err := serveEnrolledRescue(t.Context(), c.args); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %q", name, err, c.want)
		}
	}
}
