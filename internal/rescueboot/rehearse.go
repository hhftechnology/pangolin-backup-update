package rescueboot

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
)

type Rehearsal struct {
	ArchiveSHA256                string `json:"archiveSha256"`
	SourceImage                  string `json:"sourceImage"`
	TargetImage                  string `json:"targetImage"`
	SourceBoot                   bool   `json:"sourceBoot"`
	TargetBoot                   bool   `json:"targetBoot"`
	RollbackBoot                 bool   `json:"rollbackBoot"`
	CandidateUsedWorkingDatabase bool   `json:"candidateUsedWorkingDatabase"`
	RollbackUsedFreshSnapshot    bool   `json:"rollbackUsedFreshSnapshot"`
	CanApply                     bool   `json:"canApply"`
}

type rehearsalBoot func(context.Context, string, string, string) (Report, error)

// RehearseSQLiteUpdate boots the source and candidate against the same working
// SQLite tree, then proves a restored pre-update copy with the pinned source.
func RehearseSQLiteUpdate(ctx context.Context, archive io.ReadSeeker, identity, archiveDigest, accountDigest string) (_ Rehearsal, resultErr error) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" || os.Geteuid() == 0 {
		return Rehearsal{}, errors.New("isolated rehearsal requires Linux amd64 and a non-root Docker operator")
	}
	if !digestPattern.MatchString(archiveDigest) || !digestPattern.MatchString(accountDigest) {
		return Rehearsal{}, errors.New("trusted archive and account ID SHA-256 values are required")
	}
	docker, err := rescueDocker()
	if err != nil {
		return Rehearsal{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Minute)
	defer cancel()
	work, err := os.MkdirTemp("/tmp", "pabu-sqlite-rehearse-")
	if err != nil {
		return Rehearsal{}, fmt.Errorf("create isolated rehearsal workspace: %w", err)
	}
	defer func() { resultErr = errors.Join(resultErr, os.RemoveAll(work)) }()
	prepared := filepath.Join(work, "baseline")
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return Rehearsal{}, fmt.Errorf("rewind rehearsal archive: %w", err)
	}
	if _, err := backup.PreparePangolinRescue(ctx, archive, prepared, backup.Limits{MaxBytes: 64 << 20, MaxFiles: 1000}, identity, archiveDigest); err != nil {
		return Rehearsal{}, err
	}
	return rehearse(ctx, prepared, work, archiveDigest, func(ctx context.Context, config, database, image string) (Report, error) {
		return bootConfig(ctx, docker, work, config, database, archiveDigest, accountDigest, image)
	})
}

func rehearse(ctx context.Context, baseline, work, archiveDigest string, check rehearsalBoot) (Rehearsal, error) {
	boot := func(config, database, image string) error {
		proof, err := check(ctx, config, database, image)
		if err != nil {
			return err
		}
		if proof.ArchiveSHA256 != archiveDigest || proof.Image != image || !proof.SetupComplete || !proof.AccountPresent {
			return errors.New("boot did not produce matching recovery evidence")
		}
		return nil
	}
	working := filepath.Join(work, "configuration")
	database, err := stageConfig(baseline, working)
	if err != nil {
		return Rehearsal{}, err
	}
	if err := boot(working, database, previousImage); err != nil {
		return Rehearsal{}, fmt.Errorf("source boot did not pass: %w", err)
	}
	targetErr := boot(working, database, Image)
	rollback := filepath.Join(work, "rollback")
	database, err = stageConfig(baseline, rollback)
	if err == nil {
		err = boot(rollback, database, previousImage)
	}
	if err != nil {
		return Rehearsal{}, errors.Join(targetErr, fmt.Errorf("rollback boot did not pass: %w", err))
	}
	if targetErr != nil {
		return Rehearsal{}, fmt.Errorf("target boot did not pass; the isolated rollback boot passed: %w", targetErr)
	}
	return Rehearsal{ArchiveSHA256: archiveDigest, SourceImage: previousImage, TargetImage: Image,
		SourceBoot: true, TargetBoot: true, RollbackBoot: true, CandidateUsedWorkingDatabase: true, RollbackUsedFreshSnapshot: true}, nil
}
