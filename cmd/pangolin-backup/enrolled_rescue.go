package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

var approvedRescueLimits = backup.Limits{MaxBytes: 128 << 20, MaxFiles: 1000}

type rescueEnrollment struct {
	DestinationID string `json:"destinationId"`
	Profile       string `json:"profile"`
	Vault         string `json:"vault"`
	RestoreRoot   string `json:"restoreRoot"`
	JournalRoot   string `json:"journalRoot"`
	IdentityFile  string `json:"identityFile"`
}

type rescueStageReview struct {
	JobID            string `json:"jobId"`
	BackupID         string `json:"backupId"`
	CiphertextSHA256 string `json:"ciphertextSHA256"`
	DestinationID    string `json:"destinationId"`
	Profile          string `json:"profile"`
	ReviewSHA256     string `json:"reviewSha256"`
}
type rescueStageOutcome struct {
	Review rescueStageReview `json:"review"`
	State  string            `json:"state"`
	At     time.Time         `json:"at"`
}

func readRescueEnrollment(path string) (rescueEnrollment, error) {
	var e rescueEnrollment
	b, err := readBounded(path, true, 8192)
	if err != nil {
		return e, err
	}
	if decodePrivateJSON(b, &e) != nil ||
		!state.ValidStageID(e.DestinationID) ||
		(e.Profile != "with-crowdsec" && e.Profile != "without-crowdsec") {
		return e, errors.New("invalid rescue enrollment")
	}
	paths := []string{e.Vault, e.RestoreRoot, e.JournalRoot}
	for i, path := range paths {
		resolved, err := filepath.EvalSymlinks(path)
		info, statErr := os.Lstat(path)
		if !filepath.IsAbs(path) || filepath.Clean(path) != path || err != nil || resolved != path ||
			statErr != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
			return e, errors.New("enrolled vault, restore and journal directories must be canonical private 0700 directories")
		}
		for _, other := range paths[:i] {
			if filepath.IsLocal(relativePath(path, other)) || filepath.IsLocal(relativePath(other, path)) {
				return e, errors.New("enrolled vault, restore and journal directories must not overlap")
			}
		}
	}
	if !filepath.IsAbs(e.IdentityFile) || filepath.Clean(e.IdentityFile) != e.IdentityFile {
		return e, errors.New("enroll an absolute normalized recovery identity path")
	}
	return e, nil
}

func relativePath(base, target string) string {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return ""
	}
	return rel
}

func runEnrolledRescue(ctx context.Context, args []string, out io.Writer) error {
	return runEnrolledRescueForProfile(ctx, args, out, "")
}

func runEnrolledRescueForProfile(ctx context.Context, args []string, out io.Writer, profile string) (resultErr error) {
	if runtime.GOOS != "linux" {
		return errors.ErrUnsupported
	}
	f := flagsFor("stage-enrolled-rescue")
	path := f.String("enrollment", "", "private operator-enrolled JSON configuration")
	job := f.String("job", "", "explicit unique staging job ID")
	archive := f.String("backup", "", "sealed archive ID without .age")
	digest := f.String("sha256", "", "trusted encrypted backup fingerprint")
	approve := f.String("approve", "", "exact SHA-256 from the staging review")
	preview := f.Bool("preview", false, "verify the ciphertext and show exact staging intent without writing")
	status := f.Bool("status", false, "read the durable outcome for this exact reviewed job")
	if err := f.Parse(args); err != nil || f.NArg() != 0 || *path == "" ||
		!state.ValidStageID(*job) || !state.ValidStageID(*archive) || !validRescueDigest(*digest) ||
		(*preview && (*approve != "" || *status)) || (!*preview && !validRescueDigest(*approve)) {
		return errors.New("use stage-enrolled-rescue --enrollment FILE --job ID --backup ID --sha256 DIGEST with --preview, --approve REVIEW, or --status --approve REVIEW")
	}
	e, err := readRescueEnrollment(*path)
	if err != nil {
		return err
	}
	if profile != "" && e.Profile != profile {
		return errors.New("staging worker profile does not match the reviewed controller enrollment")
	}
	r, err := bindRescueStageReview(e, *job, *archive, *digest)
	if err != nil {
		return err
	}
	reviewDir := filepath.Join(e.JournalRoot, r.JobID)
	target := filepath.Join(e.RestoreRoot, r.JobID)
	if !*preview && *approve != r.ReviewSHA256 {
		return errors.New("review does not match this job, backup, or destination enrollment")
	}
	if *status {
		return readRescueStageOutcome(reviewDir, r, out)
	}
	if !rescueAbsent(reviewDir) || !rescueAbsent(target) {
		return errors.New("job ID was already used or its restore destination is occupied")
	}
	sealed, err := openRegular(filepath.Join(e.Vault, r.BackupID+".age"), true)
	if err != nil {
		return err
	}
	defer func() {
		if err := sealed.Close(); err != nil {
			resultErr = errors.Join(resultErr, errors.New("could not close the staged backup input"))
		}
	}()
	if err := checkRescueCiphertext(ctx, sealed, r.CiphertextSHA256); err != nil {
		return err
	}
	if *preview {
		return json.NewEncoder(out).Encode(r)
	}
	key, err := readAgeKey(e.IdentityFile, true)
	if err != nil {
		return err
	}
	if _, err := sealed.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("rewind the matched backup: %w", err)
	}
	if err := os.Mkdir(reviewDir, 0700); err != nil {
		return errors.New("could not reserve staging job; do not retry this ID")
	}
	if err := syncRescueDirectory(e.JournalRoot); err != nil {
		return err
	}
	if err := saveRescueStageOutcome(reviewDir, r, "running"); err != nil {
		return err
	}
	_, prepErr := backup.PreparePangolinRescue(ctx, cancelReader{ctx, sealed}, target, approvedRescueLimits, key, r.CiphertextSHA256)
	state := "prepared"
	if prepErr != nil {
		state = "failed"
	}
	if err := saveRescueStageOutcome(reviewDir, r, state); err != nil {
		return err
	}
	if err := readRescueStageOutcome(reviewDir, r, out); err != nil {
		return err
	}
	if prepErr != nil {
		return errors.New("staging failed; inspect the private recovery machine before approving a new job")
	}
	return nil
}

func bindRescueStageReview(e rescueEnrollment, job, archive, digest string) (rescueStageReview, error) {
	r := rescueStageReview{JobID: job, BackupID: archive, CiphertextSHA256: digest, DestinationID: e.DestinationID, Profile: e.Profile}
	bound, err := json.Marshal(struct {
		Enrollment rescueEnrollment
		Review     rescueStageReview
	}{e, r})
	if err != nil {
		return rescueStageReview{}, fmt.Errorf("bind rescue review: %w", err)
	}
	hash := sha256.Sum256(append([]byte("pabu:enrolled-rescue-stage:v1\x00"), bound...))
	r.ReviewSHA256 = hex.EncodeToString(hash[:])
	return r, nil
}

func rescueAbsent(path string) bool {
	_, err := os.Lstat(path)
	return errors.Is(err, os.ErrNotExist)
}

func validRescueDigest(s string) bool {
	if len(s) != 64 {
		return false
	}
	b, err := hex.DecodeString(s)
	return err == nil && hex.EncodeToString(b) == s
}

func checkRescueCiphertext(ctx context.Context, f *os.File, expected string) error {
	const max = 512 << 20
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(cancelReader{ctx, f}, max+1))
	if err != nil {
		return fmt.Errorf("read enrolled backup: %w", err)
	}
	if n == 0 || n > max || hex.EncodeToString(h.Sum(nil)) != expected {
		return errors.New("enrolled backup is too large or does not match the reviewed fingerprint")
	}
	return nil
}

func saveRescueStageOutcome(dir string, r rescueStageReview, state string) error {
	f, err := os.OpenFile(filepath.Join(dir, "next.json"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return fmt.Errorf("open staging journal: %w", err)
	}
	result := json.NewEncoder(f).Encode(rescueStageOutcome{Review: r, State: state, At: time.Now().UTC()})
	if err := errors.Join(result, f.Sync(), f.Close()); err != nil {
		return fmt.Errorf("record staging outcome: %w", err)
	}
	if err := os.Rename(filepath.Join(dir, "next.json"), filepath.Join(dir, "outcome.json")); err != nil {
		return fmt.Errorf("publish staging outcome: %w", err)
	}
	return syncRescueDirectory(dir)
}

func syncRescueDirectory(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open staging journal directory: %w", err)
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return fmt.Errorf("sync staging journal directory: %w", err)
	}
	return nil
}

func readRescueStageOutcome(dir string, review rescueStageReview, out io.Writer) error {
	result, err := loadRescueStageOutcome(dir, review)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(result)
}

func loadRescueStageOutcome(dir string, review rescueStageReview) (rescueStageOutcome, error) {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return rescueStageOutcome{}, errors.New("no confirmed staging outcome in the private job directory")
	}
	b, err := readBounded(filepath.Join(dir, "outcome.json"), true, 4096)
	if err != nil {
		return rescueStageOutcome{}, errors.New("no confirmed staging outcome; do not retry this job if its journal directory exists")
	}
	var result rescueStageOutcome
	if err := decodePrivateJSON(b, &result); err != nil || result.Review != review ||
		(result.State != "running" && result.State != "prepared" && result.State != "failed") || result.At.IsZero() {
		return rescueStageOutcome{}, errors.New("the staging outcome is invalid or does not match this review")
	}
	if result.State == "running" {
		result.State = "unconfirmed"
	}
	return result, nil
}

func decodePrivateJSON(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("decode private JSON: %w", err)
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("expected exactly one JSON value")
	}
	return nil
}
