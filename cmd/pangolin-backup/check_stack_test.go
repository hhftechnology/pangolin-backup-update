//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
)

func TestArchiveCheckStackCommand(t *testing.T) {
	root := filepath.Join(t.TempDir(), "restored dir")
	if err := os.MkdirAll(filepath.Join(root, "config"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"docker-compose.yml", "config/gerbil.key"} {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(name)), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	me := strconv.Itoa(os.Getuid())
	other := strconv.Itoa(os.Getuid() + 1)
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := command(context.Background(), append([]string{"archive", "check-stack"}, args...), &out)
		return out.String(), err
	}
	if out, err := run("--stack", root, "--owner", me); err != nil || !strings.HasPrefix(out, "Ready") {
		t.Fatalf("ready stack: %q %v", out, err)
	}
	out, err := run("--stack", root, "--owner", other)
	if err == nil || !strings.Contains(out, "config/gerbil.key") || !strings.Contains(out, "sudo chown -R "+other+":"+other+" -- '"+root+"'") {
		t.Fatalf("wrong owner: %q %v", out, err)
	}
	if err := os.Chmod(filepath.Join(root, "config", "gerbil.key"), 0o666); err != nil {
		t.Fatal(err)
	}
	out, err = run("--stack", root, "--owner", me, "--json")
	var report backup.StackOwnerReport
	if err == nil || json.Unmarshal([]byte(out), &report) != nil || report.Ready || len(report.Writable) != 1 {
		t.Fatalf("json report: %q %v", out, err)
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(root, "config", "link")); err != nil {
		t.Fatal(err)
	}
	if out, err := run("--stack", root, "--owner", me); err == nil || !strings.Contains(out, "go-w") || !strings.Contains(out, "links or special files") {
		t.Fatalf("writable and link: %q %v", out, err)
	}
	for _, bad := range [][]string{{}, {"--stack"}, {"--stack", root, "extra"}, {"--stack", root, "--owner", "4294967296"}} {
		if _, err := run(bad...); err == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
	if _, err := run("--stack", filepath.Join(root, "config")); err == nil {
		t.Fatal("a folder without a Compose file passed")
	}
}

func TestRestoreOwnerNote(t *testing.T) {
	stack := backup.Manifest{Entries: []backup.Entry{{Path: "docker-compose.yml"}, {Path: "config/gerbil.key"}}}
	dbOnly := backup.Manifest{Entries: []backup.Entry{{Path: "config/db/db.sqlite"}}}
	var out bytes.Buffer
	if err := restoreOwnerNote(&out, stack, "/srv/restored", 0); err != nil || out.Len() != 0 {
		t.Fatalf("root restore: %q %v", out.String(), err)
	}
	if err := restoreOwnerNote(&out, dbOnly, "/srv/restored", 1002); err != nil || out.Len() != 0 {
		t.Fatalf("database restore: %q %v", out.String(), err)
	}
	if err := restoreOwnerNote(&out, stack, "/srv/it's", 1002); err != nil ||
		!strings.Contains(out.String(), "user 1002") || !strings.Contains(out.String(), `sudo chown -R 0:0 -- '/srv/it'\''s'`) || !strings.Contains(out.String(), "sudo pangolin-backup archive check-stack --stack '/srv/it'\\''s'") {
		t.Fatalf("stack restore as another user: %q %v", out.String(), err)
	}
}
