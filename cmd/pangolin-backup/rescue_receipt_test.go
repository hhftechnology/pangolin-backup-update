package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/rescueboot"
	"github.com/hhftechnology/pangolin-backup-update/internal/rescueproof"
)

func TestSignOnlyCompleteRescue(t *testing.T) {
	now := time.Unix(1900000000, 0)
	c := rescueproof.Challenge{
		Nonce: strings.Repeat("a", 64), Scope: strings.Repeat("b", 64), ArchiveSHA256: strings.Repeat("c", 64),
		IssuedAt: now.Add(-time.Minute).Unix(), ExpiresAt: now.Add(time.Minute).Unix(),
	}
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	report := rescueboot.HTTPSReport{
		ArchiveSHA256: c.ArchiveSHA256, SetupComplete: true, AccountPresent: true,
		RelayVerified: true, TunnelVerified: true, CrowdSecVerified: true, HTTPGuardVerified: true, HTTPGuardLifecycle: true,
	}
	r, err := signedRescueReceipt(report, c, key, now)
	if err != nil || !rescueproof.Verify(r, c, pub, now) {
		t.Fatalf("complete rehearsal did not produce verifiable evidence: %v", err)
	}
	for name, edit := range map[string]func(*rescueboot.HTTPSReport){
		"archive":   func(r *rescueboot.HTTPSReport) { r.ArchiveSHA256 = strings.Repeat("d", 64) },
		"setup":     func(r *rescueboot.HTTPSReport) { r.SetupComplete = false },
		"account":   func(r *rescueboot.HTTPSReport) { r.AccountPresent = false },
		"relay":     func(r *rescueboot.HTTPSReport) { r.RelayVerified = false },
		"tunnel":    func(r *rescueboot.HTTPSReport) { r.TunnelVerified = false },
		"decision":  func(r *rescueboot.HTTPSReport) { r.CrowdSecVerified = false },
		"lifecycle": func(r *rescueboot.HTTPSReport) { r.HTTPGuardLifecycle = false },
		"guard":     func(r *rescueboot.HTTPSReport) { r.HTTPGuardVerified = false },
		"cutover":   func(r *rescueboot.HTTPSReport) { r.CanCutOver = true },
	} {
		t.Run(name, func(t *testing.T) {
			changed := report
			edit(&changed)
			if r, err := signedRescueReceipt(changed, c, key, now); err == nil || r.Signature != "" {
				t.Fatal("issued evidence for an incomplete rehearsal")
			}
		})
	}
}

func TestReadRescueReceiptInputs(t *testing.T) {
	now := time.Unix(1900000000, 0)
	c := rescueproof.Challenge{
		Nonce: strings.Repeat("a", 64), Scope: strings.Repeat("b", 64), ArchiveSHA256: strings.Repeat("c", 64),
		IssuedAt: now.Add(-time.Minute).Unix(), ExpiresAt: now.Add(time.Minute).Unix(),
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	challenge, signing := filepath.Join(dir, "challenge.json"), filepath.Join(dir, "key.pem")
	if err := os.WriteFile(challenge, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(signing, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0600); err != nil {
		t.Fatal(err)
	}
	got, parsed, err := readRescueReceiptInputs(challenge, signing, c.ArchiveSHA256, now)
	if err != nil || got != c || !parsed.Equal(key) {
		t.Fatalf("valid inputs rejected: %v", err)
	}
	for _, input := range []struct {
		digest string
		at     time.Time
	}{
		{strings.Repeat("d", 64), now},
		{c.ArchiveSHA256, time.Unix(c.ExpiresAt, 0)},
	} {
		if _, _, err := readRescueReceiptInputs(challenge, signing, input.digest, input.at); err == nil {
			t.Fatal("accepted the wrong archive or time")
		}
	}
	if err := os.Chmod(signing, 0644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readRescueReceiptInputs(challenge, signing, c.ArchiveSHA256, now); err == nil {
		t.Fatal("accepted a key visible to other users")
	}
}

func TestNoCrowdSecReceiptIsBoundToExplicitProfile(t *testing.T) {
	now := time.Now()
	c := rescueproof.Challenge{
		Nonce: strings.Repeat("a", 64), Scope: strings.Repeat("b", 64), ArchiveSHA256: strings.Repeat("c", 64),
		IssuedAt: now.Add(-time.Minute).Unix(), ExpiresAt: now.Add(time.Minute).Unix(), Profile: rescueproof.ProfileWithoutCrowdSec,
	}
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	report := rescueboot.HTTPSReport{ArchiveSHA256: c.ArchiveSHA256, SetupComplete: true, AccountPresent: true,
		RelayVerified: true, TunnelVerified: true, NoCrowdSecState: true}
	signed, err := signedRescueReceipt(report, c, key, now)
	if err != nil || signed.Profile != rescueproof.ProfileWithoutCrowdSec || !rescueproof.Verify(signed, c, pub, now) {
		t.Fatalf("exact enrolled no-CrowdSec receipt failed: %v", err)
	}
	forceFull := c
	forceFull.Profile = ""
	if rescueproof.Verify(signed, forceFull, pub, now) {
		t.Fatal("transport-only proof validated as a full protection proof")
	}
	if _, err := signedRescueReceipt(report, forceFull, key, now); err == nil {
		t.Fatal("signed a full CrowdSec profile with no guard evidence")
	}
	report.NoCrowdSecState = false
	if _, err := signedRescueReceipt(report, c, key, now); err == nil {
		t.Fatal("signed receipt without the verified archive layout")
	}
	report.NoCrowdSecState, report.HTTPGuardVerified = true, true
	if _, err := signedRescueReceipt(report, c, key, now); err == nil {
		t.Fatal("signed a contradictory no-CrowdSec proof")
	}
}
