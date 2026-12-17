package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/hhftechnology/pangolin-backup-update/internal/rescueboot"
)

func rehearseSQLiteUpdate(ctx context.Context, args []string, out io.Writer, rehearse func(context.Context, io.ReadSeeker, string, string, string) (rescueboot.Rehearsal, error)) (resultErr error) {
	f := flagsFor("rehearse-sqlite-update")
	run := f.Bool("isolated-local-docker", false, "permit temporary no-network containers on a disposable local Linux Docker engine")
	input := f.String("archive", "", "encrypted Pangolin 1.28.2 SQLite recovery bundle")
	identityFile := f.String("identity-file", "", "private recovery identity file")
	digest := f.String("expected-sha256", "", "trusted ciphertext SHA-256")
	account := f.String("account-sha256", "", "independently recorded account ID SHA-256")
	source := f.String("source-version", "", "source SQLite Pangolin version")
	target := f.String("target-version", "", "target SQLite Pangolin version")
	if err := f.Parse(args); err != nil || f.NArg() != 0 || !*run || *source != "1.28.2" || *target != "1.28.3" ||
		*input == "" || *identityFile == "" || !validReviewDigest(*digest) || !validReviewDigest(*account) {
		return errors.New("use rehearse-sqlite-update --isolated-local-docker --source-version 1.28.2 --target-version 1.28.3 --archive FILE --identity-file FILE --expected-sha256 DIGEST --account-sha256 DIGEST")
	}
	key, err := readAgeKey(*identityFile, true)
	if err != nil {
		return err
	}
	archive, err := openRegular(*input, false)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, archive.Close()) }()
	result, err := rehearse(ctx, archive, key, *digest, *account)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(result)
}
