package backup

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"filippo.io/age"
)

// An age ML-KEM-768 + X25519 key is shorter than this. The bound also covers any trailing
// newline from a mounted key file, without scanning unbounded input.
const maxAgeKeyInput = 4096

var (
	errAgeRecipient = errors.New("invalid age ML-KEM-768 + X25519 backup recipient")
	errAgeIdentity  = errors.New("invalid age ML-KEM-768 + X25519 recovery identity")
	errAgeOpen      = errors.New("could not open encrypted backup with the supplied recovery identity")
)

// CreateEncrypted writes a backup directly into a binary age envelope for one
// hybrid ML-KEM-768 + X25519 recipient. It never writes a plaintext intermediate archive.
// Like Create, an error means all bytes already written to dst must be discarded.
func CreateEncrypted(dst io.Writer, stagedDir string, limits Limits, recipient string) (Manifest, error) {
	if err := limits.validate(); err != nil {
		return Manifest{}, err
	}
	key, err := hybridRecipient(recipient)
	if err != nil {
		return Manifest{}, err
	}
	w, err := age.Encrypt(dst, key)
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

// ValidateRecipient checks a public hybrid recipient without retaining key material.
func ValidateRecipient(recipient string) error {
	_, err := hybridRecipient(recipient)
	return err
}

func hybridRecipient(recipient string) (*age.HybridRecipient, error) {
	if len(recipient) > maxAgeKeyInput {
		return nil, errAgeRecipient
	}
	key, err := age.ParseHybridRecipient(strings.TrimSpace(recipient))
	if err != nil {
		return nil, errAgeRecipient
	}
	return key, nil
}

// VerifyEncrypted verifies age stream integrity and the backup manifest.
// An age recipient key is public; decryption alone does not prove provenance.
func VerifyEncrypted(src io.Reader, limits Limits, identity string) (Manifest, error) {
	if err := limits.validate(); err != nil {
		return Manifest{}, err
	}
	r, err := openEncrypted(src, identity)
	if err != nil {
		return Manifest{}, err
	}
	return Verify(r, limits)
}

// RestoreEncrypted extracts to Restore's private sibling staging directory.
// Restore verifies the inner archive and reads the decrypted stream to EOF
// before publishing, which also requires age's authenticated final frame.
func RestoreEncrypted(src io.Reader, destination string, limits Limits, identity string) (Manifest, error) {
	if err := limits.validate(); err != nil {
		return Manifest{}, err
	}
	r, err := openEncrypted(src, identity)
	if err != nil {
		return Manifest{}, err
	}
	return Restore(r, destination, limits)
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
