package hostssh

import (
	"crypto/subtle"
	"errors"
	"net"
	"slices"

	"golang.org/x/crypto/ssh"
)

// hostKeyFamilies is the order in which a pinned connection asks for host
// keys. Go's default order puts RSA first, so a stock OpenSSH server with
// Ed25519, ECDSA and RSA keys would only ever show its RSA key, and an
// Ed25519 pin copied from the console could never match. Host certificates
// are left out, because a pin names a plain key, and so is SHA-1 ssh-rsa.
//
// Each ECDSA curve is a kind of its own: a server picks the first algorithm
// in the client's list that it has, so offering all curves together would
// only ever show its P-256 key.
var hostKeyFamilies = [][]string{
	{ssh.KeyAlgoED25519},
	{ssh.KeyAlgoECDSA256},
	{ssh.KeyAlgoECDSA384},
	{ssh.KeyAlgoECDSA521},
	{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256},
}

// familyOf returns the index in hostKeyFamilies of a public key's type.
func familyOf(keyType string) int {
	for i, family := range hostKeyFamilies {
		for _, alg := range family {
			if alg == keyType || (keyType == ssh.KeyAlgoRSA && (alg == ssh.KeyAlgoRSASHA512 || alg == ssh.KeyAlgoRSASHA256)) {
				return i
			}
		}
	}
	return len(hostKeyFamilies)
}

// HostKeyAlgorithms lists every host key algorithm a pinned connection may
// negotiate, in the order it prefers them.
func HostKeyAlgorithms() []string { return slices.Concat(hostKeyFamilies...) }

// Handshake opens an SSH client that accepts only the host key whose SHA-256
// fingerprint is pin. It asks for Ed25519 first, then each ECDSA curve, then
// RSA with SHA-2 signatures. When the server shows a key that is not the
// pinned key, it opens a new connection with dial and asks for the kinds
// after that key's, so it connects at most once per key the server has. Every key the server shows is checked against the
// pin before authentication, so no key is trusted without it.
//
// dial must return a new transport each time, with any deadline and
// cancellation the caller needs. Handshake closes every transport except the
// one it returns with the client.
func Handshake(dial func() (net.Conn, error), addr string, cfg ssh.ClientConfig, pin string) (net.Conn, *ssh.Client, error) {
	if !ValidFingerprint(pin) {
		return nil, nil, ErrHostKey
	}
	var shown string
	cfg.HostKeyCallback = func(_ string, _ net.Addr, key ssh.PublicKey) error {
		shown = key.Type()
		if subtle.ConstantTimeCompare([]byte(ssh.FingerprintSHA256(key)), []byte(pin)) != 1 {
			return ErrHostKey
		}
		return nil
	}
	mismatch := false
	for i := 0; i < len(hostKeyFamilies); {
		raw, err := dial()
		if err != nil {
			return nil, nil, err
		}
		attempt := cfg
		attempt.HostKeyAlgorithms = slices.Concat(hostKeyFamilies[i:]...)
		shown = ""
		conn, channels, requests, err := ssh.NewClientConn(raw, addr, &attempt)
		if err == nil {
			return raw, ssh.NewClient(conn, channels, requests), nil
		}
		_ = raw.Close()
		var negotiation *ssh.AlgorithmNegotiationError
		switch {
		case errors.Is(err, ErrHostKey):
			// The server showed another of its keys, and it has none of the
			// kinds offered before that one. Ask for the kinds after it.
			mismatch = true
			i = max(i, familyOf(shown)) + 1
		case mismatch && errors.As(err, &negotiation):
			// It has no key of the remaining kinds, so none matched the pin.
			return nil, nil, ErrHostKey
		default:
			return nil, nil, err
		}
	}
	return nil, nil, ErrHostKey
}
