package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadCredential(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	file := filepath.Join(dir, "operator")
	want := strings.Repeat("a", 48)
	if err := os.WriteFile(file, []byte(want+"\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := readCredential(file)
	if err != nil || got != want {
		t.Fatalf("unexpected read result: %v", err)
	}
	for _, rejected := range []string{dir, filepath.Join(dir, "missing")} {
		if _, err := readCredential(rejected); err == nil {
			t.Fatal("accepted a missing or nonregular file")
		}
	}
}

func TestConfigBlocksInvalidValuesBeforeListening(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "operator")
	if err := os.WriteFile(file, []byte(strings.Repeat("b", 48)), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PABU_PROJECT", "pangolin")
	t.Setenv("PABU_LISTEN", "127.0.0.1:8080")
	t.Setenv("PABU_BACKUP_DIRECTORY", "/data/backups")
	t.Setenv("PABU_OPERATOR_TOKEN_FILE", file)
	t.Setenv("PABU_UI_DIRECTORY", dir)
	t.Setenv("PABU_STATE_PATH", filepath.Join(dir, "state", "controller.sqlite"))

	for _, tc := range []struct{ name, value, message string }{
		{"PABU_LISTEN", "localhost:0", "nonzero port"},
		{"PABU_PROJECT", "UNSAFE", "lowercase Compose"},
		{"PABU_BACKUP_DIRECTORY", "/", "absolute subdirectory"},
		{"PABU_BACKUP_DIRECTORY", "/data/../etc", "absolute subdirectory"},
		{"PABU_OPERATOR_TOKEN_FILE", dir, "regular file"},
		{"PABU_UI_DIRECTORY", filepath.Join(dir, "missing"), "open the UI build directory"},
	} {
		t.Run(tc.name+"/"+tc.message, func(t *testing.T) {
			t.Setenv(tc.name, tc.value)
			if err := run(context.Background()); err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("want refusal containing %q, got %v", tc.message, err)
			}
		})
	}
	if err := run(context.Background()); err == nil || !strings.Contains(err.Error(), "missing index.html") {
		t.Fatalf("want missing UI refusal, got %v", err)
	}
}

func TestPrivateListenerPolicy(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, listen, origin string
		privateBind, allowed bool
	}{
		{"loopback IPv4", "127.0.0.1:8080", "", false, true},
		{"loopback IPv6", "[::1]:8080", "", false, true},
		{"accidental bind all", ":8080", "", false, false},
		{"opt-in without exact origin", ":8080", "", true, false},
		{"origin without opt-in", ":8080", "https://backup.example.test", false, false},
		{"no public HTTP", ":8080", "http://backup.example.test", true, false},
		{"private HTTPS ingress", ":8080", "https://backup.example.test", true, true},
		{"private container to localhost", ":8080", "http://127.0.0.1:8088", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := controllerListen(tc.listen, tc.origin, tc.privateBind); (err == nil) != tc.allowed {
				t.Fatalf("listener acceptance = %v, want %v", err == nil, tc.allowed)
			}
		})
	}
}

// A plain-HTTP LAN origin is refused with a message that says what is
// accepted and what to do instead (issue 61), and an HTTPS LAN IP passes.
func TestPrivateListenerOriginMessage(t *testing.T) {
	t.Parallel()
	_, err := controllerListen(":8080", "http://192.168.1.10:8085", true)
	if err == nil {
		t.Fatal("plain HTTP on a LAN address must be refused")
	}
	for _, want := range []string{"exact address you open the dashboard at", "loopback", "SSH tunnel", "HTTPS in front"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("origin refusal %q lacks %q", err, want)
		}
	}
	if _, err := controllerListen(":8080", "https://192.168.1.10:8443", true); err != nil {
		t.Fatalf("HTTPS on a LAN address must be accepted: %v", err)
	}
	_, err = controllerListen(":8080", "http://[0:0:0:0:0:0:0:1]:8088", true)
	if err == nil || !strings.Contains(err.Error(), "use http://[::1]:8088") {
		t.Fatalf("long IPv6 loopback refusal = %v", err)
	}
	_, err = controllerListen(":8080", "", true)
	if err == nil || !strings.Contains(err.Error(), "exact address you open the dashboard at") {
		t.Fatalf("missing origin refusal = %v", err)
	}
}

func TestCredentialRejectsUnsafeFileAndTruncatedInput(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	name := filepath.Join(dir, "operator")
	token := strings.Repeat("a", 256)
	for _, tc := range []struct {
		label, content string
		mode           os.FileMode
		allowed        bool
	}{
		{"maximum with CRLF", token + "\r\n", 0600, true},
		{"trusted group", token, 0640, true},
		{"world readable", token, 0644, false},
		{"group writable", token, 0660, false},
		{"truncated prefix", strings.Repeat("b", 32) + strings.Repeat("\n", 300), 0600, false},
		{"two trailing lines", token + "\n\n", 0600, false},
		{"internal newline", token[:128] + "\n" + token[128:], 0600, false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			if err := os.WriteFile(name, []byte(tc.content), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(name, tc.mode); err != nil {
				t.Fatal(err)
			}
			if _, err := readCredential(name); (err == nil) != tc.allowed {
				t.Fatalf("credential acceptance = %v, want %v", err == nil, tc.allowed)
			}
		})
	}
	link := filepath.Join(dir, "operator-link")
	if err := os.Symlink(name, link); err != nil {
		t.Fatal(err)
	}
	if _, err := readCredential(link); err == nil {
		t.Fatal("accepted linked credential")
	}
}
