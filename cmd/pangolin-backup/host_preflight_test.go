package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/hostssh"
	"golang.org/x/crypto/ssh"
)

func testSSHKey(t *testing.T) (ssh.Signer, ed25519.PrivateKey) {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return signer, key
}

func TestPreflightCLIEnforcesPinBeforeAuthentication(t *testing.T) {
	host, _ := testSSHKey(t)
	wrong, _ := testSSHKey(t)
	client, key := testSSHKey(t)
	block, err := ssh.MarshalPrivateKey(key, "disposable-local-fixture")
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(t.TempDir(), "client.key")
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(block), 0600); err != nil {
		t.Fatal(err)
	}
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := listener.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := listener.SetDeadline(time.Now().Add(8 * time.Second)); err != nil {
		t.Fatal(err)
	}
	calls := new(atomic.Int32)
	fixture := &ssh.ServerConfig{PublicKeyCallback: func(meta ssh.ConnMetadata, public ssh.PublicKey) (*ssh.Permissions, error) {
		calls.Add(1)
		if meta.User() != "pabu-lab" || !bytes.Equal(public.Marshal(), client.PublicKey().Marshal()) {
			return nil, errors.New("fixture credential did not match")
		}
		return nil, nil
	}}
	fixture.AddHostKey(host)
	first := make(chan error, 1)
	retry := make(chan error, 1)
	second := make(chan error, 1)
	go func() {
		first <- servePreflightFixture(listener, fixture)
		// After the Ed25519 key fails the pin, the client asks once more for
		// ECDSA or RSA keys, which this fixture does not have.
		retry <- servePreflightFixture(listener, fixture)
		second <- servePreflightFixture(listener, fixture)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var output bytes.Buffer
	args := func(pin string) []string {
		return []string{
			"host-preflight", "--address", listener.Addr().String(), "--user", "pabu-lab",
			"--host-key", pin, "--key-file", keyPath, "--project", "pangolin-lab",
		}
	}
	if err := command(ctx, args(ssh.FingerprintSHA256(wrong.PublicKey())), &output); !errors.Is(err, hostssh.ErrHostKey) {
		t.Fatalf("wrong pin error: %v", err)
	}
	if err := <-first; err == nil {
		t.Fatal("wrong-key session unexpectedly authenticated")
	}
	if err := <-retry; err == nil {
		t.Fatal("wrong-key retry unexpectedly authenticated")
	}
	if calls.Load() != 0 || output.Len() != 0 {
		t.Fatal("credential callback or output occurred before host verification")
	}
	if err := command(ctx, args(ssh.FingerprintSHA256(host.PublicKey())), &output); err != nil {
		t.Fatal(err)
	}
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	var report hostssh.Report
	if err := json.Unmarshal(output.Bytes(), &report); err != nil || report.Project != "pangolin-lab" ||
		report.FreeBytes != 2048 || len(report.Ports) != 1 || report.Ports[0].Port != 443 || report.Ports[0].Busy {
		t.Fatalf("unexpected read-only response: %+v, %v", report, err)
	}
}

func servePreflightFixture(listener *net.TCPListener, config *ssh.ServerConfig) (resultErr error) {
	c, err := listener.AcceptTCP()
	if err != nil {
		return err
	}
	defer func() {
		if err := c.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			resultErr = errors.Join(resultErr, err)
		}
	}()
	if err := c.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	_, channels, globals, err := ssh.NewServerConn(c, config)
	if err != nil {
		return err
	}
	go ssh.DiscardRequests(globals)
	ch, open := <-channels
	if !open || ch.ChannelType() != "session" {
		return errors.New("fixture expected one session")
	}
	session, requests, err := ch.Accept()
	if err != nil {
		return err
	}
	req, open := <-requests
	if !open || req.Type != "exec" {
		return errors.New("fixture expected read-only exec")
	}
	var payload struct{ Command string }
	if err := ssh.Unmarshal(req.Payload, &payload); err != nil || payload.Command != "pabu-host-v1" {
		return errors.New("unexpected remote operation")
	}
	if err := req.Reply(true, nil); err != nil {
		return err
	}
	if _, err := session.Write([]byte(`{"version":1,"project":"pangolin-lab","freeBytes":2048,"ports":[{"protocol":"tcp","port":443,"busy":false}]}`)); err != nil {
		return err
	}
	if _, err := session.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0})); err != nil {
		return err
	}
	return session.Close()
}
