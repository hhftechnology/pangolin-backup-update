package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

// controllerEnv sets the environment for a working controller and returns
// its listen address and state path.
func controllerEnv(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	token := filepath.Join(dir, "operator")
	if err := os.WriteFile(token, []byte(strings.Repeat("b", 48)), 0600); err != nil {
		t.Fatal(err)
	}
	ui := filepath.Join(dir, "ui")
	if err := os.Mkdir(ui, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ui, "index.html"), []byte("<!doctype html><title>fixture</title>"), 0600); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(dir, "state", "controller.sqlite")
	t.Setenv("PABU_PROJECT", "pangolin")
	t.Setenv("PABU_LISTEN", addr)
	t.Setenv("PABU_BACKUP_DIRECTORY", "/data/backups")
	t.Setenv("PABU_OPERATOR_TOKEN_FILE", token)
	t.Setenv("PABU_UI_DIRECTORY", ui)
	t.Setenv("PABU_STATE_PATH", statePath)
	return addr, statePath
}

func TestRunServesUntilCancelled(t *testing.T) {
	addr, _ := controllerEnv(t)
	t.Setenv("PABU_AUDIT_RETENTION", "500")
	t.Setenv("PABU_TRUSTED_PROXIES", "10.0.0.0/8, 192.168.1.5")
	t.Setenv("PABU_UNKNOWN_SETTING_FOR_TEST", "x")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx) }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var out bytes.Buffer
		if err := healthcheckCommand([]string{"http://" + addr + "/healthz"}, &out); err == nil {
			if out.String() != "ok\n" {
				t.Fatalf("healthcheck printed %q", out.String())
			}
			break
		}
		select {
		case err := <-done:
			t.Fatalf("controller stopped early: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("controller did not start")
		}
		time.Sleep(25 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("shutdown returned %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("controller did not stop")
	}
}

func TestRunRefusesBadOptionalSettings(t *testing.T) {
	for name, env := range map[string][2]string{
		"audit retention":  {"PABU_AUDIT_RETENTION", "many"},
		"trusted proxies":  {"PABU_TRUSTED_PROXIES", "10.0.0.0/99"},
		"trusted address":  {"PABU_TRUSTED_PROXIES", "not-an-ip"},
		"auto quarantine":  {"PABU_ARCHIVE_AUTO_QUARANTINE", "yes"},
		"retries":          {"PABU_BACKUP_MAX_RETRIES", "2x"},
		"freshness":        {"PABU_BACKUP_FRESHNESS_HOURS", " 1"},
		"schedule weekday": {"PABU_BACKUP_WEEKDAYS", "Funday"},
	} {
		t.Run(name, func(t *testing.T) {
			controllerEnv(t)
			t.Setenv(env[0], env[1])
			if name == "schedule weekday" {
				t.Setenv("PABU_BACKUP_TIME", "02:00")
				t.Setenv("PABU_BACKUP_TIMEZONE", "UTC")
			}
			if err := run(context.Background()); err == nil {
				t.Fatal("bad setting accepted")
			}
		})
	}
	t.Run("state path", func(t *testing.T) {
		controllerEnv(t)
		blocker := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(blocker, nil, 0600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PABU_STATE_PATH", filepath.Join(blocker, "controller.sqlite"))
		if err := run(context.Background()); err == nil || !strings.Contains(err.Error(), "open controller state") {
			t.Fatalf("got %v", err)
		}
	})
}

func TestParseTrustedProxiesAndIntegers(t *testing.T) {
	got, err := parseTrustedProxies(" 10.0.0.0/8, ,::ffff:192.0.2.7 ,2001:db8::/32")
	if _, wide := parseTrustedProxies("0.0.0.0/0"); wide == nil {
		t.Fatal("unbounded proxy trust accepted")
	}
	if err != nil || len(got) != 3 || got[1].String() != "192.0.2.7/32" {
		t.Fatalf("got %v %v", got, err)
	}
	if got, err := parseTrustedProxies(""); err != nil || got != nil {
		t.Fatalf("empty list: %v %v", got, err)
	}
	t.Setenv("PABU_TEST_INT", "")
	if n, err := parseOptionalIntEnv("PABU_TEST_INT", 7); n != 7 || err != nil {
		t.Fatalf("fallback %d %v", n, err)
	}
	t.Setenv("PABU_TEST_INT", "12")
	if n, err := parseOptionalIntEnv("PABU_TEST_INT", 7); n != 12 || err != nil {
		t.Fatalf("value %d %v", n, err)
	}
	for _, bad := range []string{"012", "1.5", "+3"} {
		t.Setenv("PABU_TEST_INT", bad)
		if _, err := parseOptionalIntEnv("PABU_TEST_INT", 0); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
}

func TestHealthcheckCommand(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer ok.Close()
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) }))
	defer failing.Close()
	var out bytes.Buffer
	if err := healthcheckCommand([]string{ok.URL}, &out); err != nil || out.String() != "ok\n" {
		t.Fatalf("healthy server: %v %q", err, out.String())
	}
	if err := healthcheckCommand([]string{failing.URL}, &out); err == nil || !strings.Contains(err.Error(), "503") {
		t.Fatalf("failing server: %v", err)
	}
	// The default target follows PABU_LISTEN, using loopback for a wildcard bind.
	port := strings.TrimPrefix(ok.URL, "http://127.0.0.1:")
	t.Setenv("PABU_LISTEN", "0.0.0.0:"+port)
	if err := healthcheckCommand(nil, &out); err != nil {
		t.Fatalf("default target: %v", err)
	}
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	unused := closed.Addr().(*net.TCPAddr).Port
	_ = closed.Close()
	if err := healthcheckCommand([]string{"http://127.0.0.1:" + strconv.Itoa(unused) + "/healthz"}, &out); err == nil {
		t.Fatal("closed port reported healthy")
	}
}

func TestCheckConfigAndDoctor(t *testing.T) {
	_, statePath := controllerEnv(t)
	var out bytes.Buffer
	if err := command(context.Background(), []string{"check-config"}, &out); err != nil || out.String() != "Configuration valid\nMode: writable\n" {
		t.Fatalf("valid config: %v %q", err, out.String())
	}
	db, err := state.Open(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	vault := t.TempDir()
	if err := os.Chmod(vault, 0700); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := command(context.Background(), []string{"doctor"}, &out); err != nil {
		t.Fatalf("doctor: %v %s", err, out.String())
	}
	var report struct {
		OK     bool
		Checks map[string]string
	}
	if json.Unmarshal(out.Bytes(), &report) != nil || !report.OK || report.Checks["config"] != "ok" || report.Checks["sqlite"] != "ok (offline)" {
		t.Fatalf("doctor report %s", out.String())
	}
	// A vault without the rest of the archive settings would stop the
	// controller, so doctor's config check fails too while the vault itself
	// is still reported as private.
	t.Setenv("PABU_ARCHIVE_VAULT_DIRECTORY", vault)
	out.Reset()
	if err := command(context.Background(), []string{"doctor"}, &out); err == nil {
		t.Fatalf("doctor passed an archive vault the controller refuses: %s", out.String())
	}
	if json.Unmarshal(out.Bytes(), &report) != nil || report.OK || report.Checks["vault"] != "ok" ||
		!strings.Contains(report.Checks["config"], "staged archive") {
		t.Fatalf("doctor report %s", out.String())
	}

	if err := os.Chmod(vault, 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PABU_ARCHIVE_RESCUE_MAILBOX", t.TempDir())
	t.Setenv("PABU_UI_DIRECTORY", filepath.Join(t.TempDir(), "missing"))
	t.Setenv("PABU_STATE_PATH", filepath.Join(t.TempDir(), "absent.sqlite"))
	t.Setenv("PABU_PROJECT", "Bad Project")
	out.Reset()
	if err := command(context.Background(), []string{"doctor"}, &out); err == nil {
		t.Fatal("doctor passed a broken setup")
	}
	if json.Unmarshal(out.Bytes(), &report) != nil || report.OK || report.Checks["vault"] == "ok" || report.Checks["ui"] != "missing" ||
		report.Checks["rescue_worker"] == "" || report.Checks["config"] == "ok" || report.Checks["sqlite"] == "ok (offline)" {
		t.Fatalf("doctor report %s", out.String())
	}

	for name, env := range map[string][2]string{
		"listen":    {"PABU_LISTEN", "localhost:0"},
		"directory": {"PABU_BACKUP_DIRECTORY", "relative"},
		"proxies":   {"PABU_TRUSTED_PROXIES", "nope"},
		"retries":   {"PABU_BACKUP_MAX_RETRIES", "x"},
		"freshness": {"PABU_BACKUP_FRESHNESS_HOURS", "x"},
		"schedule":  {"PABU_BACKUP_MAX_RETRIES", "50"},
		"token":     {"PABU_OPERATOR_TOKEN_FILE", "/nonexistent/token"},
	} {
		t.Run(name, func(t *testing.T) {
			controllerEnv(t)
			t.Setenv(env[0], env[1])
			if err := checkConfigCommand(&out); err == nil {
				t.Fatalf("%s accepted", env)
			}
		})
	}
}
