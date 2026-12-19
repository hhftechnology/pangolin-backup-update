package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"

	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

type approvedStage struct {
	Enrollment   string
	JobID        string
	BackupID     string
	ReviewSHA256 string
}

func (s approvedStage) supplied() bool { return s != (approvedStage{}) }

func (s approvedStage) resolve(digest string) (rescueEnrollment, rescueStageReview, error) {
	if s.Enrollment == "" || !state.ValidStageID(s.JobID) || !state.ValidStageID(s.BackupID) || !validRescueDigest(s.ReviewSHA256) || !validRescueDigest(digest) {
		return rescueEnrollment{}, rescueStageReview{}, errors.New("supply the exact stage enrollment, job, backup and review fingerprint")
	}
	enrollment, err := readRescueEnrollment(s.Enrollment)
	if err != nil {
		return enrollment, rescueStageReview{}, err
	}
	review, err := bindRescueStageReview(enrollment, s.JobID, s.BackupID, digest)
	if err != nil {
		return enrollment, review, err
	}
	if review.ReviewSHA256 != s.ReviewSHA256 {
		return enrollment, review, errors.New("approved staging job does not match this archive or enrollment")
	}
	outcome, err := loadRescueStageOutcome(filepath.Join(enrollment.JournalRoot, s.JobID), review)
	if err != nil || outcome.State != "prepared" {
		return enrollment, review, errors.New("this exact staging job has no confirmed prepared result")
	}
	return enrollment, review, nil
}

func (s approvedStage) check(ctx context.Context, archive io.Reader, identity, digest string) (rescueStageReview, error) {
	enrollment, review, err := s.resolve(digest)
	if err != nil {
		return rescueStageReview{}, err
	}
	verified, err := backup.VerifyEncryptedDigest(cancelReader{ctx, archive}, approvedRescueLimits, identity, digest)
	if err != nil {
		return rescueStageReview{}, errors.New("the encrypted backup could not be verified against the staged job")
	}
	if err := backup.MatchPreparedRescue(ctx, filepath.Join(enrollment.RestoreRoot, review.JobID), verified, approvedRescueLimits); err != nil {
		return rescueStageReview{}, err
	}
	return review, nil
}

func verifyEnrolledRescue(ctx context.Context, args []string, out io.Writer) (resultErr error) {
	f := flagsFor("verify-enrolled-rescue")
	var s approvedStage
	f.StringVar(&s.Enrollment, "enrollment", "", "private recovery enrollment")
	f.StringVar(&s.JobID, "job", "", "prepared staging job ID")
	f.StringVar(&s.BackupID, "backup", "", "sealed archive ID without .age")
	f.StringVar(&s.ReviewSHA256, "review", "", "exact approved staging review SHA-256")
	digest := f.String("sha256", "", "trusted encrypted backup fingerprint")
	if err := f.Parse(args); err != nil || f.NArg() != 0 {
		return errors.New("use verify-enrolled-rescue --enrollment FILE --job ID --backup ID --sha256 DIGEST --review REVIEW")
	}
	enrollment, _, err := s.resolve(*digest)
	if err != nil {
		return err
	}
	key, err := readAgeKey(enrollment.IdentityFile, true)
	if err != nil {
		return err
	}
	archive, err := openRegular(filepath.Join(enrollment.Vault, s.BackupID+".age"), true)
	if err != nil {
		return err
	}
	defer func() {
		if err := archive.Close(); err != nil {
			resultErr = errors.Join(resultErr, errors.New("could not close encrypted recovery input"))
		}
	}()
	review, err := s.check(ctx, archive, key, *digest)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(struct {
		StageReview      rescueStageReview `json:"stageReview"`
		Matches          bool              `json:"stagedCopyMatches"`
		ServicesVerified bool              `json:"servicesVerified"`
	}{StageReview: review, Matches: true})
}
