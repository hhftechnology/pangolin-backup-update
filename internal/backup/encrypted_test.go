package backup

import (
	"bytes"
	"errors"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"filippo.io/age"
)

func hybridAgeKey(t *testing.T) (recipient, identity string) {
	t.Helper()
	key, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	return key.Recipient().String(), key.String()
}

func encryptedFixture(t *testing.T) (blob []byte, data []byte, identity string, manifest Manifest) {
	t.Helper()
	root := stageFixture(t)
	// More than one compressed age frame. This is public fixture content, not a secret.
	data = make([]byte, 384<<10)
	if _, err := rand.NewChaCha8([32]byte{1}).Read(data); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "config", "large.bin"), data, 0600); err != nil {
		t.Fatal(err)
	}
	rec, id := hybridAgeKey(t)
	var buf bytes.Buffer
	m, err := CreateEncrypted(&buf, root, DefaultLimits(), rec+"\n")
	if err != nil {
		t.Fatal(err)
	}
	return buf.Bytes(), data, id, m
}

func TestEncryptedRoundTrip(t *testing.T) {
	blob, data, key, want := encryptedFixture(t)
	if !bytes.HasPrefix(blob, []byte("age-encryption.org/v1\n")) {
		t.Fatal("missing binary age envelope")
	}
	if _, err := Verify(bytes.NewReader(blob), DefaultLimits()); err == nil {
		t.Fatal("plaintext verifier accepted an encrypted stream")
	}
	m, err := VerifyEncrypted(bytes.NewReader(blob), DefaultLimits(), key+"\n")
	if err != nil || !reflect.DeepEqual(m, want) {
		t.Fatalf("VerifyEncrypted returned unexpected manifest or error: %v", err)
	}
	parent := t.TempDir()
	dest := filepath.Join(parent, "restore")
	reader := &observeFinalRead{Reader: bytes.NewReader(blob), onEnd: func() {
		if _, err := os.Stat(dest); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("destination appeared before age completed: %v", err)
		}
		entries, err := os.ReadDir(parent)
		if err != nil || len(entries) != 1 || !strings.HasPrefix(entries[0].Name(), ".pabu-restore-") {
			t.Fatalf("expected only private staging before age completed: %v", err)
		}
	}}
	m, err = RestoreEncrypted(reader, dest, DefaultLimits(), key)
	if err != nil || !reflect.DeepEqual(m, want) || !reader.observed {
		t.Fatalf("RestoreEncrypted returned unexpected manifest or error: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dest, "config", "large.bin"))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("restored binary differs: %v", err)
	}
}

type observeFinalRead struct {
	*bytes.Reader
	onEnd    func()
	observed bool
}

func (r *observeFinalRead) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if !r.observed && r.Len() == 0 {
		r.observed = true
		r.onEnd()
	}
	return n, err
}

func TestEncryptedRestoreRejectsInvalidInputsAtomically(t *testing.T) {
	blob, _, key, _ := encryptedFixture(t)
	_, wrongKey := hybridAgeKey(t)
	modified := bytes.Clone(blob)
	modified[len(modified)-1] ^= 1
	for _, tc := range []struct {
		name     string
		stream   []byte
		identity string
	}{
		{"wrong key", blob, wrongKey},
		{"invalid key", blob, "not-a-valid-identity"},
		{"truncated ciphertext", blob[:len(blob)-1], key},
		{"modified final frame", modified, key},
		{"ciphertext suffix", append(bytes.Clone(blob), 0), key},
		{"second envelope", append(bytes.Clone(blob), blob...), key},
		{"malformed header", []byte("not an age archive"), key},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := VerifyEncrypted(bytes.NewReader(tc.stream), DefaultLimits(), tc.identity); err == nil {
				t.Fatal("VerifyEncrypted accepted invalid input")
			}
			parent := t.TempDir()
			_, err := RestoreEncrypted(bytes.NewReader(tc.stream), filepath.Join(parent, "restore"), DefaultLimits(), tc.identity)
			if err == nil {
				t.Fatal("RestoreEncrypted accepted invalid input")
			}
			left, err := os.ReadDir(parent)
			if err != nil || len(left) != 0 {
				t.Fatalf("failed restore left stage or destination: %v", err)
			}
		})
	}
}

func TestEncryptedKeysAndLimits(t *testing.T) {
	blob, data, key, _ := encryptedFixture(t)
	rec, _ := hybridAgeKey(t)
	for _, invalid := range []string{"", "invalid-key-material-not-for-errors", strings.Repeat("x", maxAgeKeyInput+1)} {
		var dst bytes.Buffer
		_, err := CreateEncrypted(&dst, stageFixture(t), DefaultLimits(), invalid)
		if !errors.Is(err, errAgeRecipient) || dst.Len() != 0 {
			t.Fatalf("invalid recipient was not rejected before writing: %v", err)
		}
		_, err = VerifyEncrypted(bytes.NewReader(blob), DefaultLimits(), invalid)
		if !errors.Is(err, errAgeIdentity) || err.Error() != "invalid age ML-KEM-768 + X25519 recovery identity" {
			t.Fatal("expected a fixed validation error without key material")
		}
	}
	for _, invalid := range []Limits{{}, {MaxBytes: int64(len(data)) - 1, MaxFiles: 20}} {
		if _, err := VerifyEncrypted(bytes.NewReader(blob), invalid, key); err == nil {
			t.Fatal("VerifyEncrypted accepted invalid or insufficient limits")
		}
	}
	if _, err := CreateEncrypted(io.Discard, stageFixture(t), Limits{}, rec); err == nil {
		t.Fatal("CreateEncrypted accepted invalid limits")
	}
}

func TestCreateEncryptedRequiresCiphertextFinalization(t *testing.T) {
	rec, _ := hybridAgeKey(t)
	root := stageFixture(t)
	var good bytes.Buffer
	if _, err := CreateEncrypted(&good, root, DefaultLimits(), rec); err != nil {
		t.Fatal(err)
	}
	w := &limitedWriter{remaining: good.Len() - 1}
	if _, err := CreateEncrypted(w, root, DefaultLimits(), rec); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("short ciphertext write not detected: %v", err)
	}
}

type limitedWriter struct{ remaining int }

func (w *limitedWriter) Write(p []byte) (int, error) {
	n := min(len(p), w.remaining)
	w.remaining -= n
	if n < len(p) {
		return n, io.ErrShortWrite
	}
	return n, nil
}
