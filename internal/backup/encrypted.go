package backup

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"strings"

	"filippo.io/age"
)

// An age ML-KEM-768 + X25519 key list (1 to 3 comma-separated recipients) is shorter than this.
const maxAgeKeyInput = 8192
const maxAgeRecipients = 3

var (
	errAgeRecipient = errors.New("invalid age ML-KEM-768 + X25519 backup recipient")
	errAgeIdentity  = errors.New("invalid age ML-KEM-768 + X25519 recovery identity")
	errAgeOpen      = errors.New("could not open encrypted backup with the supplied recovery identity")
)

// CreateEncrypted writes a backup directly into a binary age envelope for one
// to three hybrid ML-KEM-768 + X25519 recipients (comma-separated, B-16).
// It never writes a plaintext intermediate archive.
// Like Create, an error means all bytes already written to dst must be discarded.
func CreateEncrypted(dst io.Writer, stagedDir string, limits Limits, recipient string) (Manifest, error) {
	if err := limits.validate(); err != nil {
		return Manifest{}, err
	}
	keys, err := hybridRecipients(recipient)
	if err != nil {
		return Manifest{}, err
	}
	w, err := age.Encrypt(dst, keys...)
	if err != nil {
		return Manifest{}, fmt.Errorf("start encrypted backup: %w", err)
	}
	m, err := Create(w, stagedDir, limits)
	if err != nil {
		return Manifest{}, err
	}
	if err := w.Close(); err != nil {
		return Manifest{}, fmt.Errorf("finish encrypted backup: %w", err)
	}
	return m, nil
}

// ValidateRecipient checks 1 to 3 comma-separated public hybrid recipients without retaining key material.
func ValidateRecipient(recipient string) error {
	_, err := hybridRecipients(recipient)
	return err
}

func hybridRecipients(spec string) ([]age.Recipient, error) {
	if len(spec) > maxAgeKeyInput {
		return nil, errAgeRecipient
	}
	trimmed := strings.TrimSpace(spec)
	if trimmed == "" {
		return nil, errAgeRecipient
	}
	parts := strings.Split(trimmed, ",")
	if len(parts) > maxAgeRecipients {
		return nil, errAgeRecipient
	}
	seen := make(map[string]bool, len(parts))
	keys := make([]age.Recipient, 0, len(parts))
	for _, part := range parts {
		item := strings.TrimSpace(part)
		if item == "" || seen[item] {
			return nil, errAgeRecipient
		}
		key, err := age.ParseHybridRecipient(item)
		if err != nil {
			return nil, errAgeRecipient
		}
		seen[item] = true
		keys = append(keys, key)
	}
	return keys, nil
}

// VerifyEncrypted verifies age stream integrity and the backup manifest.
// An age recipient key is public; decryption alone does not prove provenance.
func VerifyEncrypted(src io.Reader, limits Limits, identity string) (Manifest, error) {
	return VerifyEncryptedDigest(src, limits, identity, "")
}

// VerifyEncryptedDigest also checks a supplied SHA-256 of the encrypted file.
func VerifyEncryptedDigest(src io.Reader, limits Limits, identity, expected string) (Manifest, error) {
	if err := limits.validate(); err != nil {
		return Manifest{}, err
	}
	r, failure, err := openWithDigest(src, identity, expected)
	if err != nil {
		return Manifest{}, err
	}
	m, err := Verify(r, limits)
	return m, failure(err)
}

// RestoreEncrypted extracts to Restore's private sibling staging directory.
func RestoreEncrypted(src io.Reader, destination string, limits Limits, identity string) (Manifest, error) {
	return RestoreEncryptedDigest(src, destination, limits, identity, "")
}

// RestoreEncryptedDigest verifies the same byte stream it extracts before
// publishing the new destination. There is no separate, racy check-then-open.
func RestoreEncryptedDigest(src io.Reader, destination string, limits Limits, identity, expected string) (Manifest, error) {
	if err := limits.validate(); err != nil {
		return Manifest{}, err
	}
	r, failure, err := openWithDigest(src, identity, expected)
	if err != nil {
		return Manifest{}, err
	}
	m, err := Restore(r, destination, limits)
	return m, failure(err)
}

var ErrCiphertextDigestMismatch = errors.New("encrypted archive does not match the expected SHA-256")

func openWithDigest(src io.Reader, identity, expected string) (io.Reader, func(error) error, error) {
	if expected == "" {
		r, err := openEncrypted(src, identity)
		return r, func(err error) error { return err }, err
	}
	if len(expected) != sha256.Size*2 {
		return nil, nil, errors.New("expected SHA-256 must be 64 lowercase hexadecimal characters")
	}
	want, err := hex.DecodeString(expected)
	if err != nil || hex.EncodeToString(want) != expected {
		return nil, nil, errors.New("expected SHA-256 must be 64 lowercase hexadecimal characters")
	}
	sum := sha256.New()
	r, err := openEncrypted(io.TeeReader(src, sum), identity)
	if err != nil {
		return nil, nil, err
	}
	checked := &digestAtEOF{reader: r, sum: sum, expected: expected}
	return checked, func(err error) error {
		if checked.mismatch {
			return ErrCiphertextDigestMismatch
		}
		return err
	}, nil
}

type digestAtEOF struct {
	reader   io.Reader
	sum      hash.Hash
	expected string
	mismatch bool
}

func (r *digestAtEOF) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	// Age only returns EOF after authenticating its final frame and checking
	// for trailing ciphertext. Verify and Restore require that EOF, including
	// when readers buffer or gzip finishes before the encrypted stream ends.
	if errors.Is(err, io.EOF) && hex.EncodeToString(r.sum.Sum(nil)) != r.expected {
		r.mismatch = true
		return n, ErrCiphertextDigestMismatch
	}
	return n, err
}

func openEncrypted(src io.Reader, identity string) (io.Reader, error) {
	if len(identity) > maxAgeKeyInput {
		return nil, errAgeIdentity
	}
	key, err := age.ParseHybridIdentity(strings.TrimSpace(identity))
	if err != nil {
		// Never include the secret or a fragment of it in an error.
		return nil, errAgeIdentity
	}
	r, err := age.Decrypt(src, key)
	if err != nil {
		// Only report a fixed error. Upstream parse errors could contain
		// user-controlled input from the ciphertext header.
		return nil, errAgeOpen
	}
	return r, nil
}
