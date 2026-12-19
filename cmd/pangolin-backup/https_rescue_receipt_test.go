//go:build linux

package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/rescueproof"
)

// receiptFiles writes an expiring challenge for the bundle and a private
// verifier key, the way the controller hands them to the rehearsal host.
func receiptFiles(t *testing.T, b cliHTTPSBundle, change func(*rescueproof.Challenge)) (challenge, signing string) {
	t.Helper()
	now := time.Now()
	c := rescueproof.Challenge{
		Nonce: strings.Repeat("a", 64), Scope: strings.Repeat("b", 64), ArchiveSHA256: b.digest,
		IssuedAt: now.Add(-time.Minute).Unix(), ExpiresAt: now.Add(10 * time.Minute).Unix(),
	}
	if change != nil {
		change(&c)
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	challenge, signing = filepath.Join(dir, "challenge.json"), filepath.Join(dir, "key.pem")
	if err := os.WriteFile(challenge, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(signing, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0600); err != nil {
		t.Fatal(err)
	}
	return challenge, signing
}

func TestRehearseHTTPSRescueReceiptProfiles(t *testing.T) {
	b := newCLIHTTPSBundle(t)
	write := func(name, body string) string {
		path := filepath.Join(b.dir, name)
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	newt := write("newt-ok.json", `{"id":"abc123","secret":"`+strings.Repeat("s", 32)+`"}`)
	crowdsec := write("crowdsec-ok.json", `{"bouncerKey":"`+strings.Repeat("k", 24)+`","deniedIp":"172.29.237.4","unlistedIp":"172.29.237.5"}`)
	bouncer := write("bouncer.tgz", "not really a package")
	relayKey := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))
	base := func(challenge, signing string, extra ...string) []string {
		return b.args(append([]string{"--isolated-local-docker", "--account-sha256", strings.Repeat("a", 64),
			"--relay-hostname", "relay.fixture.test", "--relay-public-key", relayKey, "--newt-fixture-file", newt,
			"--receipt-challenge-file", challenge, "--receipt-signing-key-file", signing}, extra...)...)
	}
	enrolled, enrolledKey := receiptFiles(t, b, nil)
	plain, plainKey := receiptFiles(t, b, func(c *rescueproof.Challenge) { c.Profile = rescueproof.ProfileWithoutCrowdSec })
	staged, stagedKey := receiptFiles(t, b, func(c *rescueproof.Challenge) {
		c.StageJobID, c.StageReviewSHA256 = "job-1", strings.Repeat("e", 64)
	})
	expired, expiredKey := receiptFiles(t, b, func(c *rescueproof.Challenge) { c.ExpiresAt = time.Now().Add(-time.Second).Unix() })
	for name, c := range map[string]struct {
		args []string
		want string
	}{
		"enrolled without CrowdSec": {base(enrolled, enrolledKey), "requires CrowdSec and its pinned bouncer"},
		"plain with CrowdSec":       {base(plain, plainKey, "--crowdsec-fixture-file", crowdsec), "does not accept CrowdSec inputs"},
		"stage challenge alone":     {base(staged, stagedKey), "exact supplied staged job"},
		"expired challenge":         {base(expired, expiredKey), ""},
	} {
		var out bytes.Buffer
		if err := httpsRescueCommand(t.Context(), c.args, &out, true); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %q", name, err, c.want)
		}
	}
	// Valid receipt inputs move on to the boot itself, which needs a
	// disposable Docker host this test does not have; nothing is printed.
	for name, args := range map[string][]string{
		"no CrowdSec": base(plain, plainKey, "--ca-file", b.ca),
		"CrowdSec":    base(enrolled, enrolledKey, "--ca-file", b.ca, "--crowdsec-fixture-file", crowdsec, "--crowdsec-bouncer-source", bouncer),
	} {
		var out bytes.Buffer
		if err := httpsRescueCommand(t.Context(), args, &out, true); err == nil || out.Len() != 0 {
			t.Errorf("%s: boot reported success without Docker: %v %q", name, err, out.String())
		}
	}
}
