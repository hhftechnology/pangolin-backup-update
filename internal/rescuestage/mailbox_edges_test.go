package rescuestage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func privateMailbox(t *testing.T) string {
	t.Helper()
	mailbox := filepath.Join(t.TempDir(), "mailbox")
	if err := os.Mkdir(mailbox, 0700); err != nil {
		t.Fatal(err)
	}
	return mailbox
}

func TestMailboxRefusesUnsafeLocations(t *testing.T) {
	mailbox := privateMailbox(t)
	link := mailbox + "-link"
	if err := os.Symlink(mailbox, link); err != nil {
		t.Fatal(err)
	}
	shared := filepath.Join(t.TempDir(), "shared")
	if err := os.Mkdir(shared, 0755); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{"relative": "mailbox", "unclean": mailbox + "/.", "symlink": link, "shared": shared, "missing": mailbox + "-none"} {
		if _, err := Entries(path); !errors.Is(err, ErrUnavailable) {
			t.Errorf("%s: Entries = %v", name, err)
		}
		if err := WriteHeartbeat(path, "with-crowdsec", time.Time{}); err == nil {
			t.Errorf("%s: heartbeat written", name)
		}
		if _, _, err := ReadHeartbeat(path, time.Now(), 0); err == nil {
			t.Errorf("%s: heartbeat read", name)
		}
		if CleanStaleTickets(path, time.Now(), 0) != 0 {
			t.Errorf("%s: cleaned tickets", name)
		}
	}
	if hb, fresh, err := ReadHeartbeat(mailbox, time.Now(), 0); hb != nil || fresh || err != nil {
		t.Fatalf("no heartbeat yet: %v %t %v", hb, fresh, err)
	}
	if err := WriteHeartbeat(mailbox, "with-crowdsec", time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, fresh, err := ReadHeartbeat(mailbox, time.Now(), 0); !fresh || err != nil {
		t.Fatalf("default max age: %t %v", fresh, err)
	}
	if err := os.Chmod(filepath.Join(mailbox, heartbeatFile), 0644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReadHeartbeat(mailbox, time.Now(), 0); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("shared heartbeat file: %v", err)
	}
}

func TestReadJSONRejectsUnsafeFiles(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string, mode os.FileMode) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	var v Heartbeat
	if err := readJSON(write("ok.json", `{"updatedAt":"2026-12-19T00:00:00Z","profile":"p"}`, 0600), &v); err != nil || v.Profile != "p" {
		t.Fatalf("valid file: %v", err)
	}
	for name, path := range map[string]string{
		"unknown field": write("unknown.json", `{"other":1}`, 0600),
		"trailing data": write("trailing.json", `{"profile":"p"} {}`, 0600),
		"too large":     write("large.json", `{"profile":"`+strings.Repeat("x", MaxMessage)+`"}`, 0600),
		"not json":      write("text.json", `hello`, 0600),
	} {
		if err := readJSON(path, &v); !errors.Is(err, ErrUnavailable) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := os.Symlink(filepath.Join(dir, "ok.json"), filepath.Join(dir, "link.json")); err != nil {
		t.Fatal(err)
	}
	if err := readJSON(filepath.Join(dir, "link.json"), &v); !errors.Is(err, ErrUnavailable) {
		t.Errorf("symlink: %v", err)
	}
	if err := readJSON(filepath.Join(dir, "missing.json"), &v); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing: %v", err)
	}
}

func TestTakeAndCallEdges(t *testing.T) {
	mailbox := privateMailbox(t)
	if _, err := Take(filepath.Join(mailbox, "none")); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("missing ticket: %v", err)
	}
	ticket := filepath.Join(mailbox, ticketPrefix+"x")
	if err := os.Mkdir(ticket, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ticket, "claimed.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Take(ticket); !errors.Is(err, ErrHeld) {
		t.Fatalf("already claimed: %v", err)
	}
	if _, err := Call(context.Background(), mailbox, Request{Action: "nope"}); !errors.Is(err, ErrHeld) {
		t.Fatalf("invalid request: %v", err)
	}
	valid := Request{Action: Preview, Profile: "with-crowdsec", JobID: "job-1", BackupID: "backup-1", CiphertextSHA256: strings.Repeat("a", 64)}
	if _, err := Call(context.Background(), mailbox+"-none", valid); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("missing mailbox: %v", err)
	}
	for i := range capEntries {
		if err := os.Mkdir(filepath.Join(mailbox, ticketPrefix+strconv.Itoa(i)), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Call(context.Background(), mailbox, valid); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("full mailbox: %v", err)
	}
	old := time.Now().Add(time.Hour)
	if removed := CleanStaleTickets(mailbox, old, 0); removed < capEntries {
		t.Fatalf("stale tickets removed %d", removed)
	}
}
