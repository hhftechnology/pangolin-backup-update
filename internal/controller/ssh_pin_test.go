package controller

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/hostssh"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
	"golang.org/x/crypto/ssh"
)

// The live retest pinned a server's Ed25519 key, as the README says, and the
// controller failed because Go asked for the RSA key first.
func TestManagedSSHMatchesAnyPinnedKeyOfAStockServer(t *testing.T) {
	rk, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	rsaSigner, err := ssh.NewSignerFromSigner(rk)
	if err != nil {
		t.Fatal(err)
	}
	server := newFakeSSHKeys(t, func(_ string, _ io.Reader, out io.Writer) uint32 {
		_, _ = io.WriteString(out, "ok\n")
		return 0
	}, rsaSigner)
	host := state.Host{IP: server.addr.Addr().String(), SSHPort: server.addr.Port(), SSHUser: "pabu"}
	for name, pin := range map[string]string{
		"Ed25519": server.fingerprint,
		"RSA":     ssh.FingerprintSHA256(rsaSigner.PublicKey()),
	} {
		host.HostKeyFingerprint = pin
		b := &remoteSource{Host: host, PrivateKey: server.clientPEM}
		var out bytes.Buffer
		if err := b.run(context.Background(), "true", &out); err != nil || out.String() != "ok\n" {
			t.Fatalf("backup SSH with %s pin: %q %v", name, out.String(), err)
		}
		move, err := connectMove(context.Background(), host, server.signer)
		if err != nil {
			t.Fatalf("move SSH with %s pin: %v", name, err)
		}
		_ = move.Close()
	}
	host.HostKeyFingerprint = "SHA256:" + strings.Repeat("A", 43)
	b := &remoteSource{Host: host, PrivateKey: server.clientPEM}
	if err := b.run(context.Background(), "true", io.Discard); !errors.Is(err, hostssh.ErrHostKey) {
		t.Fatalf("unpinned key accepted: %v", err)
	}
	if _, err := connectMove(context.Background(), host, server.signer); !errors.Is(err, hostssh.ErrHostKey) {
		t.Fatalf("move accepted an unpinned key: %v", err)
	}
	for _, cmd := range server.ran() {
		if cmd != "true" {
			t.Fatalf("unexpected command %q", cmd)
		}
	}
}
