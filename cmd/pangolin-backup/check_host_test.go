package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/hostssh"
	"golang.org/x/crypto/ssh"
)

// serveHelperVersion answers one session with the helper's version command.
func serveHelperVersion(t *testing.T, listener *net.TCPListener, config *ssh.ServerConfig, answer string, status uint32) {
	t.Helper()
	c, err := listener.AcceptTCP()
	if err != nil {
		return
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	_, channels, globals, err := ssh.NewServerConn(c, config)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(globals)
	ch, open := <-channels
	if !open {
		return
	}
	session, requests, err := ch.Accept()
	if err != nil {
		return
	}
	req := <-requests
	var payload struct{ Command string }
	if req == nil || ssh.Unmarshal(req.Payload, &payload) != nil || payload.Command != hostssh.HelperVersionCommand {
		t.Errorf("unexpected remote command %+v", payload)
		return
	}
	_ = req.Reply(true, nil)
	_, _ = session.Write([]byte(answer))
	_, _ = session.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
	_ = session.Close()
}

func TestCheckHostComparesTheHelperRelease(t *testing.T) {
	host, _ := testSSHKey(t)
	client, key := testSSHKey(t)
	block, err := ssh.MarshalPrivateKey(key, "disposable-local-fixture")
	if err != nil {
		t.Fatal(err)
	}
	// The installer mounts the controller key as 640 root:65532.
	keyPath := filepath.Join(t.TempDir(), "ssh-key")
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(block), 0o640); err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{PublicKeyCallback: func(meta ssh.ConnMetadata, public ssh.PublicKey) (*ssh.Permissions, error) {
		if meta.User() != "pabu" || !bytes.Equal(public.Marshal(), client.PublicKey().Marshal()) {
			return nil, errors.New("not enrolled")
		}
		return nil, nil
	}}
	config.AddHostKey(host)
	pin := ssh.FingerprintSHA256(host.PublicKey())
	for _, tc := range []struct {
		name, answer string
		status       uint32
		ok           bool
		reason       string
	}{
		{"matching helper", "v1.1.0\n", 0, true, ""},
		{"older release", "v1.0.9\n", 0, false, "helper"},
		{"helper from before v1.1.0", "", 2, false, "helper"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = listener.Close() }()
			go serveHelperVersion(t, listener, config, tc.answer, tc.status)
			var out bytes.Buffer
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			err = command(ctx, []string{"check-host", "--address", listener.Addr().String(), "--user", "pabu",
				"--host-key", pin, "--key-file", keyPath, "--want-version", "v1.1.0"}, &out)
			var result checkHostResult
			if jsonErr := json.Unmarshal(out.Bytes(), &result); jsonErr != nil {
				t.Fatalf("output %q: %v", out.String(), jsonErr)
			}
			if result.OK != tc.ok || (err == nil) != tc.ok || result.Reason != tc.reason || result.Message == "" {
				t.Fatalf("result %+v, error %v", result, err)
			}
		})
	}
}

func TestCheckHostRefusesAWorldReadableKey(t *testing.T) {
	keyPath := filepath.Join(t.TempDir(), "ssh-key")
	if err := os.WriteFile(keyPath, []byte("key"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := command(t.Context(), []string{"check-host", "--address", "127.0.0.1:22", "--user", "pabu",
		"--host-key", "SHA256:" + strings.Repeat("A", 43), "--key-file", keyPath, "--want-version", "v1.1.0"}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "other users") {
		t.Fatalf("world-readable key: %v", err)
	}
}

func TestDescribeHostCheckNamesEachFailure(t *testing.T) {
	const addr, pin = "10.0.0.5:22", "SHA256:pin"
	for err, reason := range map[error]string{
		hostssh.ErrConfig:      "config",
		hostssh.ErrHostKey:     "host_key",
		hostssh.ErrUnreachable: "unreachable",
		errors.Join(hostssh.ErrUnreachable, context.DeadlineExceeded): "unreachable",
		context.DeadlineExceeded:   "timeout",
		hostssh.ErrConnection:      "sign_in",
		hostssh.ErrNoHelperVersion: "helper",
		hostssh.ErrSession:         "failed",
	} {
		r := describeHostCheck(addr, "pabu", pin, "v1.1.0", "", err)
		if r.OK || r.Reason != reason || r.Message == "" {
			t.Fatalf("%v: %+v", err, r)
		}
	}
	if r := describeHostCheck(addr, "pabu", pin, "v1.1.0", "v1.1.0", nil); !r.OK || r.HelperVersion != "v1.1.0" {
		t.Fatalf("match: %+v", r)
	}
	if r := describeHostCheck(addr, "pabu", pin, "v1.1.0", "v1.0.5", nil); r.OK || r.Reason != "helper" || !strings.Contains(r.Message, "v1.0.5, not v1.1.0") {
		t.Fatalf("mismatch: %+v", r)
	}
}
