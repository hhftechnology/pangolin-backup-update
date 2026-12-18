package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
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
	verbose := f.Bool("verbose", false, "emit debug-level worker diagnostics without secret values")
	if err := f.Parse(args); err != nil || f.NArg() != 0 || *enrollment == "" || !rescuestage.ValidMailbox(*mailbox) {
		return errors.New("use serve-enrolled-rescue --enrollment FILE --mailbox ABSOLUTE_PATH [--verbose]")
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
	// Clean stale leftover mailbox tickets and temp files on startup (R-7, R-9).
	rescuestage.CleanStaleTickets(*mailbox, time.Now(), 10*time.Minute)
	if err := rescuestage.WriteHeartbeat(*mailbox, e.Profile, time.Now()); err != nil {
		slog.Warn("rescue worker failed initial heartbeat write", "error", err)
	}
	logLevel := slog.LevelInfo
	if *verbose {
		logLevel = slog.LevelDebug
	}
	slog.Info("rescue staging worker started", "profile", e.Profile, "debug", logLevel == slog.LevelDebug)
	boot := time.Now()
	lastBeat := boot
	lastSweep := boot
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			now := time.Now()
			if now.Sub(lastBeat) >= 15*time.Second {
				if err := rescuestage.WriteHeartbeat(*mailbox, e.Profile, now); err != nil {
					slog.Warn("rescue worker heartbeat failed", "error", err)
				}
				lastBeat = now
			}
			if now.Sub(lastSweep) >= 2*time.Minute {
				rescuestage.CleanStaleTickets(*mailbox, now, 10*time.Minute)
				lastSweep = now
			}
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
				now = time.Now()
				if !ticket.Request.Valid() || ticket.Created.Before(boot) || ticket.Created.After(now) || now.Sub(ticket.Created) > 70*time.Second {
					reason := rescuestage.ReasonExpiredTicket
					if ticket.Created.After(now) {
						reason = rescuestage.ReasonClockSkew
					}
					slog.Warn("rescue ticket held before execution", "action", ticket.Request.Action, "reason", reason)
					result = rescuestage.Response{Held: true, Reason: reason}
				} else {
					result = runMailboxRescue(ctx, *enrollment, ticket.Request, *verbose)
				}
				if err := rescuestage.Respond(dir, result); err != nil && !errors.Is(err, os.ErrNotExist) {
					return errors.New("could not publish the staging worker reply")
				}
			}
		}
	}
}

func classifyRescueError(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return rescuestage.ReasonTimedOut
	case stringsContains(msg, "profile"):
		return rescuestage.ReasonProfileMismatch
	case stringsContains(msg, "already used"), stringsContains(msg, "occupied"):
		return rescuestage.ReasonJobOccupied
	case stringsContains(msg, "review does not match"):
		return rescuestage.ReasonReviewMismatch
	case stringsContains(msg, "no confirmed staging outcome"):
		return rescuestage.ReasonOutcomeMissing
	case stringsContains(msg, "does not match the reviewed fingerprint"), stringsContains(msg, "too large"):
		return rescuestage.ReasonCiphertextMismatch
	case stringsContains(msg, "identity"), stringsContains(msg, "age"):
		return rescuestage.ReasonIdentityUnavailable
	default:
		return rescuestage.ReasonExecutionFailed
	}
}

func stringsContains(haystack, needle string) bool {
	return len(needle) > 0 && bytes.Contains([]byte(haystack), []byte(needle))
}

func runMailboxRescue(parent context.Context, enrollment string, req rescuestage.Request, verbose bool) rescuestage.Response {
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
		reason := classifyRescueError(err)
		if verbose {
			slog.Debug("rescue stage request held", "action", req.Action, "reason", reason, "error", err)
		} else {
			slog.Warn("rescue stage request held", "action", req.Action, "reason", reason)
		}
		return rescuestage.Response{Held: true, Reason: reason}
	}
	if req.Action == rescuestage.Preview {
		var review rescuestage.Review
		if json.Unmarshal(out.Bytes(), &review) == nil && review.Matches(req) {
			return rescuestage.Response{Review: &review}
		}
	} else {
		var outcome rescuestage.Outcome
		if json.Unmarshal(out.Bytes(), &outcome) == nil && outcome.Review.Matches(req) {
			if err != nil {
				outcome.Reason = classifyRescueError(err)
			}
			return rescuestage.Response{Outcome: &outcome}
		}
	}
	slog.Warn("rescue worker produced malformed internal output", "action", req.Action, "outBytes", io.Discard)
	return rescuestage.Response{Held: true, Reason: rescuestage.ReasonMalformedOutput}
}
