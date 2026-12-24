package controller

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/pem"
	"io"
	"net"
	"net/netip"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"
)

// fakeSSH is an in-process SSH server for tests. Each exec request runs
// handler with the command, the session's stdin and stdout, and returns the
// exit status the client sees.
type fakeSSH struct {
	addr        netip.AddrPort
	fingerprint string
	clientPEM   string
	signer      ssh.Signer
	mu          sync.Mutex
	commands    []string
}

func (f *fakeSSH) ran() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.commands...)
}

func newFakeSSH(t *testing.T, handler func(cmd string, in io.Reader, out io.Writer) uint32) *fakeSSH {
	t.Helper()
	return newFakeSSHKeys(t, handler)
}

// newFakeSSHKeys also serves extra host keys, as a stock OpenSSH server does.
// fingerprint stays the Ed25519 key's.
func newFakeSSHKeys(t *testing.T, handler func(cmd string, in io.Reader, out io.Writer) uint32, extra ...ssh.Signer) *fakeSSH {
	t.Helper()
	_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostSigner, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		t.Fatal(err)
	}
	_, clientPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(clientPriv, "")
	if err != nil {
		t.Fatal(err)
	}
	clientSigner, err := ssh.NewSignerFromKey(clientPriv)
	if err != nil {
		t.Fatal(err)
	}
	allowed := clientSigner.PublicKey().Marshal()
	config := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		if string(key.Marshal()) != string(allowed) {
			return nil, io.ErrUnexpectedEOF
		}
		return &ssh.Permissions{}, nil
	}}
	for _, k := range extra {
		config.AddHostKey(k)
	}
	config.AddHostKey(hostSigner)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSSH{
		addr:        netip.MustParseAddrPort(ln.Addr().String()),
		fingerprint: ssh.FingerprintSHA256(hostSigner.PublicKey()),
		clientPEM:   string(pem.EncodeToMemory(block)),
		signer:      clientSigner,
	}
	var wg sync.WaitGroup
	t.Cleanup(func() { _ = ln.Close(); wg.Wait() })
	wg.Go(func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Go(func() { f.serve(conn, config, handler) })
		}
	})
	return f
}

func (f *fakeSSH) serve(conn net.Conn, config *ssh.ServerConfig, handler func(string, io.Reader, io.Writer) uint32) {
	defer func() { _ = conn.Close() }()
	_, chans, reqs, err := ssh.NewServerConn(conn, config)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	var wg sync.WaitGroup
	defer wg.Wait()
	for nc := range chans {
		if nc.ChannelType() != "session" {
			_ = nc.Reject(ssh.UnknownChannelType, "only sessions")
			continue
		}
		ch, requests, err := nc.Accept()
		if err != nil {
			continue
		}
		wg.Go(func() {
			defer func() { _ = ch.Close() }()
			for req := range requests {
				if req.Type != "exec" {
					_ = req.Reply(false, nil)
					continue
				}
				var payload struct{ Command string }
				if ssh.Unmarshal(req.Payload, &payload) != nil {
					_ = req.Reply(false, nil)
					return
				}
				_ = req.Reply(true, nil)
				f.mu.Lock()
				f.commands = append(f.commands, payload.Command)
				f.mu.Unlock()
				status := handler(payload.Command, ch, ch)
				_ = ch.CloseWrite()
				var code [4]byte
				binary.BigEndian.PutUint32(code[:], status)
				_, _ = ch.SendRequest("exit-status", false, code[:])
				return
			}
		})
	}
}
