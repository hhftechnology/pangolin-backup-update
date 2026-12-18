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

type Envelope struct {
	Request Request   `json:"request"`
	Created time.Time `json:"created"`
}

type Response struct {
	Review  *Review  `json:"review,omitempty"`
	Outcome *Outcome `json:"outcome,omitempty"`
	Held    bool     `json:"held,omitempty"`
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
	f, err := os.OpenFile(filepath.Join(dir, name+".tmp"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if err := errors.Join(json.NewEncoder(f).Encode(value), f.Close()); err != nil {
		return err
	}
	return os.Rename(filepath.Join(dir, name+".tmp"), filepath.Join(dir, name))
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
	if err != nil || len(entries) >= capEntries {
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
				return reply, ErrHeld
			}
			if request.Action == Preview {
				if result.Outcome != nil || result.Review == nil || !result.Review.Matches(request) {
					return reply, ErrUnavailable
				}
			} else if result.Review != nil || result.Outcome == nil || !result.Outcome.Review.Matches(request) ||
				result.Outcome.At.IsZero() || (result.Outcome.State != "prepared" && result.Outcome.State != "failed" && result.Outcome.State != "unconfirmed") {
				return reply, ErrUnavailable
			}
			return Reply{Review: result.Review, Outcome: result.Outcome}, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return reply, ErrUnavailable
		}
		select {
		case <-ctx.Done():
			return reply, ErrUnavailable
		case <-ticker.C:
		}
	}
}
