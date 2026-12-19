package rescuestage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const capEntries = 64
const ticketPrefix = "stage-request-"
const heartbeatFile = "heartbeat.json"

type Envelope struct {
	Request Request   `json:"request"`
	Created time.Time `json:"created"`
}

type Response struct {
	Review  *Review  `json:"review,omitempty"`
	Outcome *Outcome `json:"outcome,omitempty"`
	Held    bool     `json:"held,omitempty"`
	Reason  string   `json:"reason,omitempty"`
}

func ValidMailbox(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path
}

func openMailbox(path string) (*os.File, error) {
	if !ValidMailbox(path) {
		return nil, ErrUnavailable
	}
	resolved, err := filepath.EvalSymlinks(path)
	info, statErr := os.Lstat(path)
	if err != nil || resolved != path || statErr != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return nil, ErrUnavailable
	}
	return os.Open(path)
}

func Entries(path string) ([]os.DirEntry, error) {
	dir, err := openMailbox(path)
	if err != nil {
		return nil, err
	}
	entries, readErr := dir.ReadDir(capEntries * 2)
	if errors.Is(readErr, io.EOF) {
		readErr = nil
	}
	if err := errors.Join(readErr, dir.Close()); err != nil {
		return nil, ErrUnavailable
	}
	return entries, nil
}

func Ticket(entry os.DirEntry) bool {
	return entry.IsDir() && strings.HasPrefix(entry.Name(), ticketPrefix)
}

func writeJSON(dir, name string, value any) error {
	tmpPath := filepath.Join(dir, name+".tmp")
	_ = os.Remove(tmpPath)
	f, err := os.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if err := errors.Join(json.NewEncoder(f).Encode(value), f.Sync(), f.Close()); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, filepath.Join(dir, name)); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// WriteHeartbeat updates the worker's heartbeat file inside the private mailbox (M-10).
func WriteHeartbeat(mailbox, profile string, now time.Time) error {
	f, err := openMailbox(mailbox)
	if err != nil {
		return err
	}
	_ = f.Close()
	if now.IsZero() {
		now = time.Now()
	}
	return writeJSON(mailbox, heartbeatFile, Heartbeat{UpdatedAt: now.UTC(), Profile: profile})
}

// ReadHeartbeat checks whether the rescue worker reported a fresh heartbeat (M-10, H-5).
func ReadHeartbeat(mailbox string, now time.Time, maxAge time.Duration) (*Heartbeat, bool, error) {
	f, err := openMailbox(mailbox)
	if err != nil {
		return nil, false, err
	}
	_ = f.Close()
	var hb Heartbeat
	if err := readJSON(filepath.Join(mailbox, heartbeatFile), &hb); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if maxAge <= 0 {
		maxAge = 30 * time.Second
	}
	age := now.Sub(hb.UpdatedAt)
	return &hb, !hb.UpdatedAt.IsZero() && age >= -time.Minute && age <= maxAge, nil
}

// CleanStaleTickets removes incomplete or expired mailbox ticket directories (R-7).
func CleanStaleTickets(mailbox string, now time.Time, maxAge time.Duration) int {
	entries, err := Entries(mailbox)
	if err != nil {
		return 0
	}
	if maxAge <= 0 {
		maxAge = 10 * time.Minute
	}
	removed := 0
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasSuffix(name, ".tmp") {
			if os.Remove(filepath.Join(mailbox, name)) == nil {
				removed++
			}
			continue
		}
		if !Ticket(entry) {
			continue
		}
		ticketDir := filepath.Join(mailbox, name)
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if now.Sub(info.ModTime()) > maxAge {
			if os.RemoveAll(ticketDir) == nil {
				removed++
			}
		}
	}
	return removed
}

func readJSON(path string, dst any) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		return ErrUnavailable
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	opened, statErr := f.Stat()
	if statErr != nil || !os.SameFile(opened, info) {
		return errors.Join(ErrUnavailable, f.Close())
	}
	data, readErr := io.ReadAll(io.LimitReader(f, MaxMessage+1))
	if err := errors.Join(readErr, f.Close()); err != nil || len(data) > MaxMessage {
		return ErrUnavailable
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		return ErrUnavailable
	}
	var tail json.RawMessage
	if !errors.Is(d.Decode(&tail), io.EOF) {
		return ErrUnavailable
	}
	return nil
}

func Take(dir string) (Envelope, error) {
	var value Envelope
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return value, ErrUnavailable
	}
	active := filepath.Join(dir, "claimed.json")
	if _, err := os.Lstat(active); !errors.Is(err, os.ErrNotExist) {
		return value, ErrHeld
	}
	if err := os.Rename(filepath.Join(dir, "request.json"), active); err != nil {
		return value, err
	}
	err = readJSON(active, &value)
	return value, err
}

func Respond(dir string, result Response) error { return writeJSON(dir, "result.json", result) }

func Call(ctx context.Context, mailbox string, request Request) (Reply, error) {
	var reply Reply
	if !request.Valid() {
		return reply, ErrHeld
	}
	entries, err := Entries(mailbox)
	if err != nil {
		return reply, ErrUnavailable
	}
	ticketCount := 0
	for _, entry := range entries {
		if Ticket(entry) {
			ticketCount++
		}
	}
	if ticketCount >= capEntries {
		return reply, ErrUnavailable
	}
	ticket, err := os.MkdirTemp(mailbox, ticketPrefix)
	if err != nil {
		return reply, ErrUnavailable
	}
	if err := writeJSON(ticket, "request.json", Envelope{Request: request, Created: time.Now().UTC()}); err != nil {
		return reply, errors.Join(ErrUnavailable, os.RemoveAll(ticket))
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		var result Response
		err := readJSON(filepath.Join(ticket, "result.json"), &result)
		if err == nil {
			// This is our private, completed mailbox ticket, not the job journal.
			if err := os.RemoveAll(ticket); err != nil {
				return reply, ErrUnavailable
			}
			if result.Held {
				reason := result.Reason
				if !ValidReason(reason) {
					reason = ""
				}
				return reply, HeldError{Reason: reason}
			}
			if request.Action == Preview {
				if result.Outcome != nil || result.Review == nil || !result.Review.Matches(request) {
					return reply, ErrUnavailable
				}
			} else if result.Review != nil || result.Outcome == nil || !result.Outcome.Review.Matches(request) ||
				result.Outcome.At.IsZero() || !ValidReason(result.Outcome.Reason) ||
				(result.Outcome.State != "prepared" && result.Outcome.State != "failed" && result.Outcome.State != "unconfirmed") {
				return reply, ErrUnavailable
			}
			return Reply{Review: result.Review, Outcome: result.Outcome}, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return reply, ErrUnavailable
		}
		select {
		case <-ctx.Done():
			// If request.json was never claimed by the worker, remove the ticket cleanly (R-6).
			if os.Remove(filepath.Join(ticket, "request.json")) == nil {
				_ = os.RemoveAll(ticket)
			}
			return reply, ErrUnavailable
		case <-ticker.C:
		}
	}
}
