package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/rescueboot"
	"github.com/hhftechnology/pangolin-backup-update/internal/serviceinventory"
)

const reviewLifetime = 15 * time.Minute
const reviewUsage = "use rehearse-sqlite-update --isolated-local-docker --source-version 1.28.2 --target-version 1.28.3 --manifest PRIVATE_JSON --review-dir PRIVATE_DIR --archive FILE --expected-sha256 DIGEST --account-sha256 DIGEST with either --preview or --approve DIGEST --identity-file FILE"

type sqliteReview struct {
	Scope         rescueboot.SQLiteUpdateScope `json:"scope"`
	ArchiveSHA256 string                       `json:"archiveSha256"`
	AccountSHA256 string                       `json:"accountSha256"`
	Nonce         string                       `json:"nonce"`
	ExpiresAt     time.Time                    `json:"expiresAt"`
}

type sqliteReviewOutput struct {
	sqliteReview
	ReviewSHA256 string `json:"reviewSha256"`
	IsolatedOnly bool   `json:"isolatedOnly"`
	CanApply     bool   `json:"canApply"`
}

type sqliteRehearsalResult struct {
	rescueboot.Rehearsal
	ReviewSHA256 string    `json:"reviewSha256"`
	StartedAt    time.Time `json:"startedAt"`
	FinishedAt   time.Time `json:"finishedAt"`
	Outcome      string    `json:"outcome"`
}

type sqliteObserve func(context.Context, []byte) (rescueboot.SQLiteUpdateScope, error)
type sqliteRehearse func(context.Context, io.ReadSeeker, string, string, string, rescueboot.SQLiteUpdateScope) (rescueboot.Rehearsal, error)

func rehearseSQLiteUpdate(ctx context.Context, args []string, out io.Writer, observe sqliteObserve, rehearse sqliteRehearse) (resultErr error) {
	f := flagsFor("rehearse-sqlite-update")
	run := f.Bool("isolated-local-docker", false, "permit temporary no-network containers on a disposable local Linux Docker engine")
	input := f.String("archive", "", "encrypted Pangolin 1.28.2 SQLite recovery bundle")
	identityFile := f.String("identity-file", "", "private recovery identity file (execution only)")
	digest := f.String("expected-sha256", "", "trusted ciphertext SHA-256")
	account := f.String("account-sha256", "", "independently recorded account ID SHA-256")
	source := f.String("source-version", "", "source SQLite Pangolin version")
	target := f.String("target-version", "", "target SQLite Pangolin version")
	manifest := f.String("manifest", "", "private JSON containing one enrolled running source container")
	reviewDir := f.String("review-dir", "", "private review directory (must not exist when previewing)")
	preview := f.Bool("preview", false, "write a short-lived review without starting Docker containers")
	approved := f.String("approve", "", "execute the reviewed fingerprint once in isolation")
	if err := f.Parse(args); err != nil || f.NArg() != 0 || !*run || *source != "1.28.2" || *target != "1.28.3" ||
		*input == "" || *manifest == "" || *reviewDir == "" || !validReviewDigest(*digest) || !validReviewDigest(*account) ||
		(*preview && (*approved != "" || *identityFile != "")) || (!*preview && (!validReviewDigest(*approved) || *identityFile == "")) {
		return errors.New(reviewUsage)
	}
	enrollment, err := readBounded(*manifest, true, serviceinventory.MaxManifestBytes)
	if err != nil {
		return err
	}
	archive, err := openRegular(*input, false)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, archive.Close()) }()
	if err := checkReviewedArchive(archive, *digest); err != nil {
		return err
	}
	scope, err := observe(ctx, enrollment)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	now := time.Now().UTC()
	if *preview {
		if err := os.Mkdir(*reviewDir, 0700); err != nil {
			return errors.New("preview requires a new private rehearsal review directory")
		}
	}
	root, err := openReviewDir(*reviewDir)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, root.Close()) }()
	if *preview {
		review := sqliteReview{Scope: scope, ArchiveSHA256: *digest, AccountSHA256: *account, Nonce: rand.Text(), ExpiresAt: now.Add(reviewLifetime)}
		body, err := json.Marshal(review)
		if err != nil {
			return err
		}
		if err := writeReviewFile(root, "review.json", body); err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(sqliteReviewOutput{sqliteReview: review, ReviewSHA256: reviewDigest(body), IsolatedOnly: true})
	}
	if err := checkSQLiteApproval(root, *approved, scope, *digest, *account, now); err != nil {
		return err
	}
	key, err := readAgeKey(*identityFile, true)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := writeReviewFile(root, "consumed", []byte(*approved)); err != nil {
		return fmt.Errorf("could not consume rehearsal approval; use a fresh review directory: %w", err)
	}
	startedAt := time.Now().UTC()
	result, runErr := rehearse(ctx, archive, key, *digest, *account, scope)
	result.ArchiveSHA256, result.SourceImage, result.TargetImage = *digest, scope.SourceImage, scope.TargetImage
	outcome := "passed"
	if runErr != nil {
		outcome = "failed"
	}
	body, err := json.Marshal(sqliteRehearsalResult{Rehearsal: result, ReviewSHA256: *approved,
		StartedAt: startedAt, FinishedAt: time.Now().UTC(), Outcome: outcome})
	if err != nil {
		return errors.Join(runErr, err)
	}
	if err := writeReviewFile(root, "result.json", body); err != nil {
		return errors.Join(runErr, fmt.Errorf("could not confirm the durable rehearsal result; inspect the private journal: %w", err))
	}
	_, err = out.Write(append(body, '\n'))
	return errors.Join(runErr, err)
}

func reviewDigest(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func checkReviewedArchive(archive io.ReadSeeker, expected string) error {
	const maxCiphertext = 80 << 20 // Standalone runner restores at most 64 MiB plus framing.
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(archive, maxCiphertext+1))
	if err != nil || n == 0 || n > maxCiphertext || hex.EncodeToString(h.Sum(nil)) != expected {
		return errors.New("ciphertext does not match the trusted rehearsal backup fingerprint or exceeds the size limit")
	}
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("rewind reviewed ciphertext: %w", err)
	}
	return nil
}

func openReviewDir(path string) (*os.Root, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return nil, errors.New("rehearsal review directory must be a private real directory")
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, errors.New("could not open rehearsal review directory")
	}
	opened, err := root.Stat(".")
	if err != nil || opened.Mode().Perm() != 0700 || !os.SameFile(info, opened) {
		return nil, errors.Join(errors.New("rehearsal review directory changed while opening"), root.Close())
	}
	return root, nil
}

func writeReviewFile(root *os.Root, name string, body []byte) error {
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(body)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return err
	}
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

func checkSQLiteApproval(root *os.Root, approved string, scope rescueboot.SQLiteUpdateScope, archive, account string, now time.Time) error {
	invalid := errors.New("rehearsal approval is invalid, expired, or no longer matches the source, images, archive or account")
	info, err := root.Lstat("review.json")
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() > 4096 {
		return invalid
	}
	file, err := root.Open("review.json")
	if err != nil {
		return invalid
	}
	opened, statErr := file.Stat()
	if statErr != nil || !os.SameFile(info, opened) {
		return errors.Join(invalid, file.Close())
	}
	body, readErr := io.ReadAll(io.LimitReader(file, 4097))
	if err := errors.Join(readErr, file.Close()); err != nil || len(body) > 4096 || reviewDigest(body) != approved {
		return invalid
	}
	var review sqliteReview
	if json.Unmarshal(body, &review) != nil || review.Nonce == "" || !now.Before(review.ExpiresAt) ||
		review.ExpiresAt.After(now.Add(reviewLifetime)) || review.Scope != scope || review.ArchiveSHA256 != archive || review.AccountSHA256 != account {
		return invalid
	}
	return nil
}
