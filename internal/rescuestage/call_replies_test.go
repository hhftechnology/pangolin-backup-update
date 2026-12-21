package rescuestage

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// answerOnce takes the next ticket in mailbox and replies with resp.
func answerOnce(t *testing.T, mailbox string, resp Response) {
	t.Helper()
	go func() {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			entries, _ := Entries(mailbox)
			for _, entry := range entries {
				if !Ticket(entry) {
					continue
				}
				dir := filepath.Join(mailbox, entry.Name())
				if _, err := Take(dir); err != nil {
					continue
				}
				_ = Respond(dir, resp)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
}

func TestCallChecksWorkerReplies(t *testing.T) {
	preview := Request{Action: Preview, Profile: "with-crowdsec", JobID: "job-1", BackupID: "backup-1", CiphertextSHA256: strings.Repeat("a", 64)}
	approve := preview
	approve.Action, approve.ReviewSHA256 = Approve, strings.Repeat("b", 64)
	review := Review{JobID: "job-1", BackupID: "backup-1", CiphertextSHA256: preview.CiphertextSHA256, DestinationID: "dest", Profile: "with-crowdsec", ReviewSHA256: approve.ReviewSHA256}
	for name, c := range map[string]struct {
		req  Request
		resp Response
	}{
		"preview with an outcome":     {preview, Response{Outcome: &Outcome{Review: review, State: "prepared", At: time.Now()}}},
		"preview for another job":     {preview, Response{Review: &Review{JobID: "job-2"}}},
		"approval without an outcome": {approve, Response{Review: &review}},
		"approval in an odd state":    {approve, Response{Outcome: &Outcome{Review: review, State: "maybe", At: time.Now()}}},
		"approval with no time":       {approve, Response{Outcome: &Outcome{Review: review, State: "prepared"}}},
	} {
		t.Run(name, func(t *testing.T) {
			mailbox := privateMailbox(t)
			answerOnce(t, mailbox, c.resp)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if _, err := Call(ctx, mailbox, c.req); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("accepted the reply: %v", err)
			}
		})
	}
	mailbox := privateMailbox(t)
	answerOnce(t, mailbox, Response{Held: true, Reason: "Not A Valid Reason!"})
	_, err := Call(t.Context(), mailbox, preview)
	var held HeldError
	if !errors.As(err, &held) || held.Reason != "" {
		t.Fatalf("held reply with an invalid reason: %v %+v", err, held)
	}
}
