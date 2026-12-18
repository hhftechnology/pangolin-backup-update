package main

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
	"github.com/hhftechnology/pangolin-backup-update/internal/rescueboot"
	"github.com/hhftechnology/pangolin-backup-update/internal/rescueproof"
)

func httpsRescueCommand(ctx context.Context, args []string, out io.Writer, boot bool) (resultErr error) {
	name, extra := "prepare-https-rescue", "--destination NEWDIR"
	if boot {
		name, extra = "rehearse-https-rescue", "--isolated-local-docker --account-sha256 DIGEST"
	}
	f := flagsFor(name)
	profile := backup.HTTPSRescueProfile{}
	f.StringVar(&profile.Origin, "origin", "", "unchanged dashboard HTTPS origin")
	f.StringVar(&profile.BaseDomain, "base-domain", "", "unchanged base domain")
	f.StringVar(&profile.LeafSHA256, "leaf-sha256", "", "independently recorded leaf certificate DER hash")
	version := f.String("source-version", "", "exact SQLite Pangolin source version")
	input := f.String("archive", "", "encrypted Pangolin SQLite and HTTPS recovery bundle")
	secretFile := f.String("server-secret-file", "", "private file containing the original Pangolin server secret")
	identity := f.String("identity-file", "", "private recovery identity file")
	digest := f.String("expected-sha256", "", "independently recorded ciphertext SHA-256")
	var dest, account, newtFile, crowdSecFile, bouncerFile string
	var allowDocker bool
	var challengeFile, signingFile string
	var stage approvedStage
	if boot {
		f.StringVar(&stage.Enrollment, "stage-enrollment", "", "private approved recovery stage enrollment")
		f.StringVar(&stage.JobID, "stage-job", "", "prepared staging job ID")
		f.StringVar(&stage.BackupID, "stage-backup", "", "approved sealed archive ID")
		f.StringVar(&stage.ReviewSHA256, "stage-review", "", "exact approved stage review SHA-256")
		f.StringVar(&challengeFile, "receipt-challenge-file", "", "optional expiring challenge for the enrolled isolated profile")
		f.StringVar(&signingFile, "receipt-signing-key-file", "", "private PKCS#8 PEM Ed25519 verifier key")
		f.BoolVar(&allowDocker, "isolated-local-docker", false, "permit boot on a disposable local Docker host")
		f.StringVar(&account, "account-sha256", "", "independently recorded preexisting account ID SHA-256")
		f.StringVar(&newtFile, "newt-fixture-file", "", "private JSON with the existing isolated Newt ID and secret")
		f.StringVar(&crowdSecFile, "crowdsec-fixture-file", "", "private JSON with the original CrowdSec bouncer key and comparison addresses")
		f.StringVar(&bouncerFile, "crowdsec-bouncer-source", "", "local tar.gz matching the supported pinned bouncer SHA-256")
	} else {
		f.StringVar(&dest, "destination", "", "new project directory in a private parent")
	}
	relayHost := f.String("relay-hostname", "", "optional unchanged separate Gerbil hostname")
	relayKey := f.String("relay-public-key", "", "independently recorded Gerbil WireGuard public key")
	caFile := f.String("ca-file", "", "optional trusted PEM CA for the original hostname")
	if err := f.Parse(args); err != nil || f.NArg() != 0 || *version != "1.28.3" || *input == "" || *identity == "" ||
		*secretFile == "" || !validReviewDigest(*digest) || profile.Origin == "" || profile.BaseDomain == "" ||
		!validReviewDigest(profile.LeafSHA256) || (boot && (!allowDocker || !validReviewDigest(account))) || (!boot && dest == "") {
		return fmt.Errorf("use %s --source-version 1.28.3 --archive FILE --identity-file FILE --server-secret-file FILE --expected-sha256 DIGEST --origin HTTPS_ORIGIN --base-domain NAME --leaf-sha256 DIGEST %s [--ca-file CA] [--relay-hostname NAME --relay-public-key KEY]", name, extra)
	}
	if (*relayHost == "") != (*relayKey == "") {
		return errors.New("specify both relay hostname and original public key for relay rehearsal")
	}
	if *relayHost != "" {
		if !boot {
			return errors.New("relay boot is only supported by the isolated rehearsal command")
		}
		profile.Relay = &backup.RescueRelay{Hostname: *relayHost, PublicKey: *relayKey}
	}
	if stage.supplied() && (profile.Relay == nil || newtFile == "") {
		return errors.New("a staged-job rehearsal requires original relay and isolated Newt inputs")
	}
	var challenge rescueproof.Challenge
	var signingKey ed25519.PrivateKey
	if challengeFile != "" || signingFile != "" {
		if challengeFile == "" || signingFile == "" || profile.Relay == nil || newtFile == "" {
			return errors.New("receipt signing requires the challenge, signing key, original relay and isolated Newt fixture")
		}
		var err error
		challenge, signingKey, err = readRescueReceiptInputs(challengeFile, signingFile, *digest, time.Now())
		if err != nil {
			return err
		}
		if challenge.StageBound() != stage.supplied() ||
			(challenge.StageBound() && (stage.JobID != challenge.StageJobID || stage.ReviewSHA256 != challenge.StageReviewSHA256)) {
			return errors.New("challenge is not for the exact supplied staged job and approval")
		}
		switch challenge.RequiredProfile() {
		case rescueproof.Profile:
			if crowdSecFile == "" || bouncerFile == "" {
				return errors.New("the enrolled recovery profile requires CrowdSec and its pinned bouncer")
			}
		case rescueproof.ProfileWithoutCrowdSec:
			if crowdSecFile != "" || bouncerFile != "" {
				return errors.New("the enrolled no-CrowdSec profile does not accept CrowdSec inputs")
			}
			profile.RequireNoCrowdSec = true
		}
	}
	secret, err := readBounded(*secretFile, true, 257)
	if err != nil {
		return errors.New("could not read the private original Pangolin server secret")
	}
	profile.ServerSecret = strings.TrimSuffix(string(secret), "\n")
	key, err := readAgeKey(*identity, true)
	if err != nil {
		return err
	}
	archive, err := openRegular(*input, false)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, archive.Close()) }()
	reader := cancelReader{ctx, archive}
	if boot {
		var stagedReview rescueStageReview
		if stage.supplied() {
			stagedReview, err = stage.check(ctx, reader, key, *digest)
			if err != nil {
				return err
			}
			if challenge.StageBound() && ((challenge.RequiredProfile() == rescueproof.ProfileWithoutCrowdSec) != (stagedReview.Profile == "without-crowdsec")) {
				return errors.New("signed challenge profile does not match the stage enrollment")
			}
			if stagedReview.Profile == "without-crowdsec" {
				if crowdSecFile != "" || bouncerFile != "" {
					return errors.New("the staged job profile does not accept CrowdSec inputs")
				}
				profile.RequireNoCrowdSec = true
			} else if crowdSecFile == "" || bouncerFile == "" {
				return errors.New("the staged job profile requires CrowdSec and its pinned bouncer")
			}
			if _, err := archive.Seek(0, io.SeekStart); err != nil {
				return errors.New("could not rewind the approved archive for independent rehearsal extraction")
			}
		}
		var ca []byte
		if *caFile != "" {
			ca, err = readBounded(*caFile, false, 64<<10)
			if err != nil || len(ca) == 0 {
				return errors.New("could not read the trusted rehearsal CA file")
			}
		}
		var newt *rescueboot.NewtFixtureCredential
		if newtFile != "" {
			var credential rescueboot.NewtFixtureCredential
			raw, err := readBounded(newtFile, true, 512)
			if err != nil || jsonv2.Unmarshal(raw, &credential, jsonv2.RejectUnknownMembers(true)) != nil {
				return errors.New("expected a private, bounded Newt fixture file with id and secret")
			}
			newt = &credential
		}
		var crowdsec *rescueboot.CrowdSecFixture
		if crowdSecFile != "" {
			var fixture rescueboot.CrowdSecFixture
			raw, err := readBounded(crowdSecFile, true, 512)
			if err != nil || jsonv2.Unmarshal(raw, &fixture, jsonv2.RejectUnknownMembers(true)) != nil {
				return errors.New("expected a private, bounded CrowdSec fixture file")
			}
			crowdsec = &fixture
		}
		var bouncer []byte
		if bouncerFile != "" {
			bouncer, err = readBounded(bouncerFile, false, 16<<20)
			if err != nil || len(bouncer) == 0 {
				return errors.New("could not read the bounded local bouncer package")
			}
		}
		report, err := rescueboot.RunHTTPS(ctx, reader, profile, ca, key, *digest, account, newt, crowdsec, bouncer)
		if err != nil {
			return err
		}
		if signingKey != nil {
			if err := ctx.Err(); err != nil {
				return err
			}
			receipt, err := signedRescueReceipt(report, challenge, signingKey, time.Now())
			if err != nil {
				return err
			}
			if stage.supplied() {
				return json.NewEncoder(out).Encode(struct {
					rescueboot.HTTPSReport
					StageReview       rescueStageReview   `json:"stageReview"`
					StagedCopyMatches bool                `json:"stagedCopyMatches"`
					Receipt           rescueproof.Receipt `json:"receipt"`
				}{report, stagedReview, true, receipt})
			}
			return json.NewEncoder(out).Encode(struct {
				rescueboot.HTTPSReport
				Receipt rescueproof.Receipt `json:"receipt"`
			}{report, receipt})
		}
		if stage.supplied() {
			return json.NewEncoder(out).Encode(struct {
				rescueboot.HTTPSReport
				StageReview       rescueStageReview `json:"stageReview"`
				StagedCopyMatches bool              `json:"stagedCopyMatches"`
			}{report, stagedReview, true})
		}
		return json.NewEncoder(out).Encode(report)
	}
	profile.Roots, err = stagedRoots(*caFile)
	if err != nil {
		return err
	}
	if err := backup.PrepareHTTPSRescue(ctx, reader, dest, profile, key, *digest); err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, "Prepared a private, isolated Pangolin and Traefik HTTPS rehearsal. No services started, and no DNS changed.")
	return err
}
