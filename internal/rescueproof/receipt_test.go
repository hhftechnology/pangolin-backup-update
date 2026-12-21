package rescueproof

import (
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"
	"time"
)

func TestReceiptVerification(t *testing.T) {
	now := time.Unix(1900000000, 0)
	challenge := Challenge{
		Nonce: strings.Repeat("a", 64), Scope: strings.Repeat("b", 64), ArchiveSHA256: strings.Repeat("c", 64),
		IssuedAt: now.Add(-time.Minute).Unix(), ExpiresAt: now.Add(time.Minute).Unix(),
	}
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	wrong, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	r, err := Sign(challenge, key, now)
	if err != nil || !Verify(r, challenge, pub, now) {
		t.Fatalf("receipt did not verify: %v", err)
	}
	reissued := challenge
	reissued.Nonce = strings.Repeat("d", 64)
	if Verify(r, reissued, pub, now) || Verify(r, challenge, wrong, now) ||
		Verify(r, challenge, pub, now.Add(-time.Second)) || Verify(r, challenge, pub, time.Unix(challenge.ExpiresAt, 0)) {
		t.Fatal("receipt accepted for the wrong challenge, key or time")
	}
	for _, edit := range []func(*Receipt){
		func(r *Receipt) { r.Challenge.ArchiveSHA256 = strings.Repeat("d", 64) },
		func(r *Receipt) { r.Challenge.Scope = strings.Repeat("d", 64) },
		func(r *Receipt) { r.CompletedAt-- },
		func(r *Receipt) { r.Profile += "-other" },
		func(r *Receipt) { r.Signature = strings.Repeat("0", 128) },
	} {
		tampered := r
		edit(&tampered)
		if Verify(tampered, tampered.Challenge, pub, now) {
			t.Fatal("tampered receipt accepted")
		}
	}
	tooLong := challenge
	tooLong.ExpiresAt += 20 * 60
	if _, err := Sign(tooLong, key, now); err == nil {
		t.Fatal("accepted an overlong challenge")
	}
}
