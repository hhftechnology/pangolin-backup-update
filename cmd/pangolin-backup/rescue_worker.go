package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/rescuestage"
)

func serveEnrolledRescue(ctx context.Context, args []string) error {
	if runtime.GOOS != "linux" {
		return errors.ErrUnsupported
	}
	f := flagsFor("serve-enrolled-rescue")
	enrollment := f.String("enrollment", "", "private worker enrollment")
	mailbox := f.String("mailbox", "", "dedicated, empty private mailbox directory")
	if err := f.Parse(args); err != nil || f.NArg() != 0 || *enrollment == "" || !rescuestage.ValidMailbox(*mailbox) {
		return errors.New("use serve-enrolled-rescue --enrollment FILE --mailbox ABSOLUTE_PATH")
	}
	e, err := readRescueEnrollment(*enrollment)
	if err != nil {
		return err
	}
	for _, p := range []string{e.Vault, e.RestoreRoot, e.JournalRoot} {
		if filepath.IsLocal(relativePath(*mailbox, p)) || filepath.IsLocal(relativePath(p, *mailbox)) {
			return errors.New("the staging mailbox must not expose the vault, restore directory or journal")
		}
	}
	absoluteEnrollment, err := filepath.Abs(*enrollment)
	if err != nil || filepath.IsLocal(relativePath(*mailbox, absoluteEnrollment)) ||
		filepath.IsLocal(relativePath(*mailbox, e.IdentityFile)) {
		return errors.New("the staging mailbox must not expose recovery configuration or keys")
	}
	if _, err := rescuestage.Entries(*mailbox); err != nil {
		return errors.New("staging worker needs a canonical private 0700 mailbox")
	}
	boot := time.Now()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			entries, err := rescuestage.Entries(*mailbox)
			if err != nil {
				continue
			}
			for _, entry := range entries {
				if ctx.Err() != nil {
					return nil
				}
				if !rescuestage.Ticket(entry) {
					continue
				}
				dir := filepath.Join(*mailbox, entry.Name())
				ticket, err := rescuestage.Take(dir)
				if err != nil {
					if info, err := entry.Info(); err == nil && time.Since(info.ModTime()) > 15*time.Minute {
						if err := os.RemoveAll(dir); err != nil {
							return errors.New("could not clear an expired staging request")
						}
					}
					continue
				}
				var result rescuestage.Response
				now := time.Now()
				if !ticket.Request.Valid() || ticket.Created.Before(boot) || ticket.Created.After(now) || now.Sub(ticket.Created) > 70*time.Second {
					result.Held = true
				} else {
					result = runMailboxRescue(ctx, *enrollment, ticket.Request)
				}
				if err := rescuestage.Respond(dir, result); err != nil && !errors.Is(err, os.ErrNotExist) {
					return errors.New("could not publish the staging worker reply")
				}
			}
		}
	}
}

func runMailboxRescue(parent context.Context, enrollment string, req rescuestage.Request) rescuestage.Response {
	args := []string{"--enrollment", enrollment, "--job", req.JobID, "--backup", req.BackupID, "--sha256", req.CiphertextSHA256}
	switch req.Action {
	case rescuestage.Preview:
		args = append(args, "--preview")
	case rescuestage.Approve:
		args = append(args, "--approve", req.ReviewSHA256)
	case rescuestage.Status:
		args = append(args, "--status", "--approve", req.ReviewSHA256)
	}
	ctx, cancel := context.WithTimeout(parent, 60*time.Second)
	defer cancel()
	var out bytes.Buffer
	err := runEnrolledRescueForProfile(ctx, args, &out, req.Profile)
	if (err != nil && out.Len() == 0) || out.Len() > rescuestage.MaxMessage {
		return rescuestage.Response{Held: true}
	}
	if req.Action == rescuestage.Preview {
		var review rescuestage.Review
		if json.Unmarshal(out.Bytes(), &review) == nil && review.Matches(req) {
			return rescuestage.Response{Review: &review}
		}
	} else {
		var outcome rescuestage.Outcome
		if json.Unmarshal(out.Bytes(), &outcome) == nil && outcome.Review.Matches(req) {
			return rescuestage.Response{Outcome: &outcome}
		}
	}
	return rescuestage.Response{Held: true}
}
