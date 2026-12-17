package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"runtime"
	"strings"

	"github.com/hhftechnology/pangolin-backup-update/internal/serviceinventory"
	"github.com/hhftechnology/pangolin-backup-update/internal/updateplan"
)

// recheckUpdate compares a reviewed fingerprint to a fresh local observation.
// It performs no backup, restore or apply and does not grant approval.
func recheckUpdate(ctx context.Context, args []string, out io.Writer, observe func(context.Context, []byte) (serviceinventory.Report, error)) error {
	f := flagsFor("recheck-update")
	local := f.Bool("local-docker", false, "explicitly permit a read-only local Docker observation")
	manifest := f.String("manifest", "", "private JSON with exact enrolled container names")
	targets := f.String("targets", "", "private JSON with reviewed image targets")
	reviewed := f.String("reviewed-sha256", "", "previously reviewed plan SHA-256")
	if err := f.Parse(args); err != nil || f.NArg() != 0 || !*local || *manifest == "" || *targets == "" || !validReviewDigest(*reviewed) {
		return errors.New("use recheck-update --local-docker --manifest PRIVATE_JSON --targets PRIVATE_JSON --reviewed-sha256 DIGEST")
	}
	if runtime.GOOS != "linux" {
		return errors.New("local Docker recheck requires Linux")
	}
	enrollment, err := readBounded(*manifest, true, serviceinventory.MaxManifestBytes)
	if err != nil {
		return err
	}
	proposed, err := readBounded(*targets, true, updateplan.MaxTargetsBytes)
	if err != nil {
		return err
	}
	report, err := observe(ctx, enrollment)
	if err != nil {
		return err
	}
	input, err := json.Marshal(report)
	if err != nil {
		return errors.New("could not encode the current service observation")
	}
	preview, err := updateplan.Build(input, proposed)
	if err != nil {
		return err
	}
	if preview.PlanSHA256 != *reviewed {
		return errors.New("live observation did not match the reviewed update fingerprint; build and review a new dry run")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(preview)
}

func validReviewDigest(digest string) bool {
	if len(digest) != 64 || digest != strings.ToLower(digest) {
		return false
	}
	_, err := hex.DecodeString(digest)
	return err == nil
}
