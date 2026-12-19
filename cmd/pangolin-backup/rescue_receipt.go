package main

import (
	"crypto/ed25519"
	"crypto/x509"
	jsonv2 "encoding/json/v2"
	"encoding/pem"
	"errors"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/rescueboot"
	"github.com/hhftechnology/pangolin-backup-update/internal/rescueproof"
)

func readRescueReceiptInputs(challengeFile, signingFile, digest string, now time.Time) (rescueproof.Challenge, ed25519.PrivateKey, error) {
	var c rescueproof.Challenge
	data, err := readBounded(challengeFile, false, 1024)
	if err != nil || jsonv2.Unmarshal(data, &c, jsonv2.RejectUnknownMembers(true)) != nil ||
		!c.ValidAt(now) || c.ArchiveSHA256 != digest {
		return c, nil, errors.New("expected a current recovery challenge for this exact backup fingerprint")
	}
	data, err = readBounded(signingFile, true, 512)
	if err != nil {
		return c, nil, errors.New("could not read the private recovery signing key")
	}
	block, tail := pem.Decode(data)
	if block == nil || block.Type != "PRIVATE KEY" || len(tail) != 0 || len(block.Headers) != 0 {
		return c, nil, errors.New("expected one PKCS#8 PEM Ed25519 signing key")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	key, ok := parsed.(ed25519.PrivateKey)
	if err != nil || !ok {
		return c, nil, errors.New("expected one PKCS#8 PEM Ed25519 signing key")
	}
	return c, key, nil
}

func signedRescueReceipt(report rescueboot.HTTPSReport, challenge rescueproof.Challenge, key ed25519.PrivateKey, now time.Time) (rescueproof.Receipt, error) {
	if report.ArchiveSHA256 != challenge.ArchiveSHA256 || !report.SetupComplete || !report.AccountPresent ||
		!report.RelayVerified || !report.TunnelVerified || report.CanCutOver {
		return rescueproof.Receipt{}, errors.New("the enrolled isolated recovery profile was not verified")
	}
	switch challenge.RequiredProfile() {
	case rescueproof.Profile:
		if !report.CrowdSecVerified || !report.HTTPGuardVerified || !report.HTTPGuardLifecycle {
			return rescueproof.Receipt{}, errors.New("the required CrowdSec decisions and enforcement lifecycle were not verified")
		}
	case rescueproof.ProfileWithoutCrowdSec:
		if report.CrowdSecVerified || report.HTTPGuardVerified || report.HTTPGuardLifecycle || !report.NoCrowdSecState {
			return rescueproof.Receipt{}, errors.New("the explicitly enrolled no-CrowdSec layout was not verified")
		}
	}
	return rescueproof.Sign(challenge, key, now)
}
