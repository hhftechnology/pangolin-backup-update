//go:build linux

package main

import (
	"bytes"
	"database/sql"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStagePangolinSQLiteCommand(t *testing.T) {
	compose := t.TempDir()
	dbPath := filepath.Join(compose, "config", "db", "db.sqlite")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), "CREATE TABLE routes (name TEXT)"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(t.TempDir(), "private")
	if err := os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	stage := filepath.Join(parent, "stage")
	if err := command(t.Context(), []string{"stage-pangolin-sqlite", "--compose-dir", compose, "--new-stage", stage}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "not a full stack backup") {
		t.Fatalf("unexpected output %q", out.String())
	}
	if err := command(t.Context(), []string{"stage-pangolin-sqlite", "--compose-dir", compose, "--new-stage", stage}, &out); err == nil {
		t.Fatal("staged over an existing directory")
	}
}

// Commands that reach a network or a container stop with an error when the
// other side is not there, and print nothing.
func TestNetworkCommandsFailClosed(t *testing.T) {
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := closed.Addr().String()
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	key := filepath.Join(dir, "key")
	if err := os.WriteFile(key, []byte("not a real key"), 0600); err != nil {
		t.Fatal(err)
	}
	b := newCLIHTTPSBundle(t)
	digest := strings.Repeat("a", 64)
	for name, args := range map[string][]string{
		"staged HTTPS":    {"verify-staged-https", "--hostname", "app.example.org", "--address", addr, "--path", "/ready", "--sha256", digest},
		"staged Pangolin": {"probe-staged-pangolin", "--hostname", "app.example.org", "--address", addr},
		"host preflight":  {"host-preflight", "--address", addr, "--user", "pabu", "--host-key", "SHA256:" + strings.Repeat("A", 43), "--key-file", key, "--project", "pangolin"},
		"boot rescue": {"boot-rescue", "--isolated-local-docker", "--source-version", "1.28.3", "--archive", b.archive,
			"--identity-file", b.identity, "--expected-sha256", b.digest, "--account-sha256", digest},
		"healthcheck": {"healthcheck", "http://" + addr + "/healthz"},
	} {
		var out bytes.Buffer
		if err := command(t.Context(), args, &out); err == nil || out.Len() != 0 {
			t.Errorf("%s: got %v with output %q", name, err, out.String())
		}
	}
}
