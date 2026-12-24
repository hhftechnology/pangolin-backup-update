package hostssh

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"net"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

type hostKeys struct{ ed, ec, rsa ssh.Signer }

func newHostKeys(t *testing.T) hostKeys {
	t.Helper()
	sign := func(k crypto.Signer) ssh.Signer {
		s, err := ssh.NewSignerFromSigner(k)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	_, ed, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rk, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return hostKeys{sign(ed), sign(ec), sign(rk)}
}

// multiKeyServer is an SSH server holding several host keys, as a stock
// OpenSSH install does. It counts connections and authentication attempts.
func multiKeyServer(t *testing.T, keys ...ssh.Signer) (addr string, conns, auths *atomic.Int32) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	conns, auths = &atomic.Int32{}, &atomic.Int32{}
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) {
		auths.Add(1)
		return nil, nil
	}}
	for _, k := range keys {
		cfg.AddHostKey(k)
	}
	go func() {
		for {
			raw, err := l.Accept()
			if err != nil {
				return
			}
			conns.Add(1)
			go func() {
				defer func() { _ = raw.Close() }()
				_ = raw.SetDeadline(time.Now().Add(5 * time.Second))
				conn, channels, global, err := ssh.NewServerConn(raw, cfg)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(global)
				go func() {
					for ch := range channels {
						_ = ch.Reject(ssh.Prohibited, "test")
					}
				}()
				_ = conn.Wait()
			}()
		}
	}()
	return l.Addr().String(), conns, auths
}

func handshakeTo(t *testing.T, addr, pin string) error {
	t.Helper()
	client := testSigner(t)
	dial := func() (net.Conn, error) { return net.DialTimeout("tcp", addr, 5*time.Second) }
	raw, c, err := Handshake(dial, addr, ssh.ClientConfig{User: "pabu", Auth: []ssh.AuthMethod{ssh.PublicKeys(client.signer)}}, pin)
	if err == nil {
		if raw == nil {
			t.Fatal("no transport returned")
		}
		_ = c.Close()
	}
	return err
}

func TestHandshakeMatchesAnyPinnedKeyOfAMultiKeyServer(t *testing.T) {
	keys := newHostKeys(t)
	for name, c := range map[string]struct {
		pin   ssh.Signer
		conns int32
	}{
		"Ed25519 pin": {keys.ed, 1},
		"ECDSA pin":   {keys.ec, 2},
		"RSA pin":     {keys.rsa, 3},
	} {
		addr, conns, _ := multiKeyServer(t, keys.rsa, keys.ec, keys.ed)
		if err := handshakeTo(t, addr, ssh.FingerprintSHA256(c.pin.PublicKey())); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := conns.Load(); got != c.conns {
			t.Errorf("%s: %d connections, want %d", name, got, c.conns)
		}
	}
}

func TestHandshakeRefusesKeysThatDoNotMatchThePin(t *testing.T) {
	keys := newHostKeys(t)
	stranger := ssh.FingerprintSHA256(newHostKeys(t).ed.PublicKey())
	addr, conns, auths := multiKeyServer(t, keys.rsa, keys.ec, keys.ed)
	if err := handshakeTo(t, addr, stranger); !errors.Is(err, ErrHostKey) {
		t.Fatalf("wrong pin: %v", err)
	}
	if conns.Load() != 3 || auths.Load() != 0 {
		t.Fatalf("%d connections, %d sign-in attempts", conns.Load(), auths.Load())
	}
	// A server with only one kind of key needs one connection when it
	// matches, and stops at the first kind it lacks when it does not.
	addr, conns, _ = multiKeyServer(t, keys.rsa)
	if err := handshakeTo(t, addr, ssh.FingerprintSHA256(keys.rsa.PublicKey())); err != nil || conns.Load() != 1 {
		t.Fatalf("RSA-only server: %v after %d connections", err, conns.Load())
	}
	addr, conns, auths = multiKeyServer(t, keys.ed)
	if err := handshakeTo(t, addr, stranger); !errors.Is(err, ErrHostKey) || conns.Load() != 2 || auths.Load() != 0 {
		t.Fatalf("Ed25519-only server: %v after %d connections", err, conns.Load())
	}
	if err := handshakeTo(t, addr, "not a pin"); !errors.Is(err, ErrHostKey) {
		t.Fatalf("invalid pin: %v", err)
	}
	dialErr := errors.New("refused")
	if _, _, err := Handshake(func() (net.Conn, error) { return nil, dialErr }, addr, ssh.ClientConfig{}, stranger); !errors.Is(err, dialErr) {
		t.Fatalf("dial error: %v", err)
	}
}

func TestHostKeyAlgorithmsAreModern(t *testing.T) {
	algs := HostKeyAlgorithms()
	if algs[0] != ssh.KeyAlgoED25519 || slices.Contains(algs, ssh.KeyAlgoRSA) || slices.Contains(algs, ssh.CertAlgoRSAv01) {
		t.Fatalf("host key order %v", algs)
	}
	insecure := ssh.InsecureAlgorithms().HostKeys
	for _, a := range algs {
		if slices.Contains(insecure, a) {
			t.Fatalf("insecure host key algorithm %s", a)
		}
	}
}

func TestHandshakeAsksForEachECDSACurve(t *testing.T) {
	keys := newHostKeys(t)
	p384, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ec384, err := ssh.NewSignerFromSigner(p384)
	if err != nil {
		t.Fatal(err)
	}
	addr, conns, _ := multiKeyServer(t, keys.rsa, keys.ec, ec384)
	// No Ed25519 key: the first try shows P-256, the second P-384.
	if err := handshakeTo(t, addr, ssh.FingerprintSHA256(ec384.PublicKey())); err != nil || conns.Load() != 2 {
		t.Fatalf("P-384 pin: %v after %d connections", err, conns.Load())
	}
	addr, conns, _ = multiKeyServer(t, keys.rsa, keys.ec, ec384)
	if err := handshakeTo(t, addr, ssh.FingerprintSHA256(keys.rsa.PublicKey())); err != nil || conns.Load() != 3 {
		t.Fatalf("RSA pin: %v after %d connections", err, conns.Load())
	}
	if familyOf(ssh.KeyAlgoRSA) != len(hostKeyFamilies)-1 || familyOf("unknown") != len(hostKeyFamilies) {
		t.Fatal("key type families")
	}
}
