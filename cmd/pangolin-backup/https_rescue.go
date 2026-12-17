package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
)

func prepareHTTPSRescue(ctx context.Context, args []string, out io.Writer) error {
	f := flagsFor("prepare-https-rescue")
	profile := backup.HTTPSRescueProfile{}
	f.StringVar(&profile.Origin, "origin", "", "unchanged dashboard HTTPS origin")
	f.StringVar(&profile.BaseDomain, "base-domain", "", "unchanged base domain")
	f.StringVar(&profile.LeafSHA256, "leaf-sha256", "", "independently recorded leaf certificate DER hash")
	version := f.String("source-version", "", "exact SQLite Pangolin source version")
	input := f.String("archive", "", "encrypted Pangolin SQLite and HTTPS recovery bundle")
	secretFile := f.String("server-secret-file", "", "private file containing the original Pangolin server secret")
	identity := f.String("identity-file", "", "private recovery identity file")
	digest := f.String("expected-sha256", "", "independently recorded ciphertext SHA-256")
	dest := f.String("destination", "", "new project directory in a private parent")
	caFile := f.String("ca-file", "", "optional trusted PEM CA for the original hostname")
	if err := f.Parse(args); err != nil || f.NArg() != 0 || *version != "1.28.3" || *input == "" || *identity == "" || *secretFile == "" || *digest == "" || *dest == "" ||
		profile.Origin == "" || profile.BaseDomain == "" || profile.LeafSHA256 == "" {
		return errors.New("use prepare-https-rescue --source-version 1.28.3 --archive FILE --identity-file FILE --server-secret-file FILE --expected-sha256 DIGEST --origin HTTPS_ORIGIN --base-domain NAME --leaf-sha256 DIGEST --destination NEWDIR [--ca-file CA]")
	}
	roots, err := stagedRoots(*caFile)
	if err != nil {
		return err
	}
	profile.Roots = roots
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
	if err := errors.Join(backup.PrepareHTTPSRescue(ctx, cancelReader{ctx, archive}, *dest, profile, key, *digest), archive.Close()); err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, "Prepared a private, isolated Pangolin and Traefik HTTPS rehearsal. No services started, and no DNS changed.")
	return err
}
