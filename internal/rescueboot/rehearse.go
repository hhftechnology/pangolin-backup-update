package rescueboot

import (
	"context"
	"errors"
	"fmt"
	"io"
)

type Rehearsal struct {
	ArchiveSHA256 string `json:"archiveSha256"`
	SourceImage   string `json:"sourceImage"`
	TargetImage   string `json:"targetImage"`
	SourceBoot    bool   `json:"sourceBoot"`
	TargetBoot    bool   `json:"targetBoot"`
	RollbackBoot  bool   `json:"rollbackBoot"`
	CanApply      bool   `json:"canApply"`
}

type bootCheck func(context.Context, io.Reader, string, string, string, string) (Report, error)

// RehearseSQLiteUpdate tests the one supported image pair. Each boot uses a
// fresh verified copy of the original database, never a production upgrade
// or an in-place downgrade of a migrated database.
func RehearseSQLiteUpdate(ctx context.Context, archive io.ReadSeeker, identity, archiveDigest, accountDigest string) (Rehearsal, error) {
	return rehearse(ctx, archive, identity, archiveDigest, accountDigest, boot)
}

func rehearse(ctx context.Context, archive io.ReadSeeker, identity, archiveDigest, accountDigest string, check bootCheck) (Rehearsal, error) {
	if !digestPattern.MatchString(archiveDigest) || !digestPattern.MatchString(accountDigest) {
		return Rehearsal{}, errors.New("trusted archive and account ID SHA-256 values are required")
	}
	for _, step := range []struct{ name, image string }{
		{"source", previousImage}, {"target", Image}, {"rollback", previousImage},
	} {
		if err := ctx.Err(); err != nil {
			return Rehearsal{}, err
		}
		if _, err := archive.Seek(0, io.SeekStart); err != nil {
			return Rehearsal{}, fmt.Errorf("rewind archive for %s boot: %w", step.name, err)
		}
		proof, err := check(ctx, archive, identity, archiveDigest, accountDigest, step.image)
		if err != nil {
			return Rehearsal{}, fmt.Errorf("%s boot did not pass: %w", step.name, err)
		}
		if proof.ArchiveSHA256 != archiveDigest || proof.Image != step.image || !proof.SetupComplete || !proof.AccountPresent {
			return Rehearsal{}, fmt.Errorf("%s boot did not produce matching recovery evidence", step.name)
		}
	}
	return Rehearsal{
		ArchiveSHA256: archiveDigest, SourceImage: previousImage, TargetImage: Image,
		SourceBoot: true, TargetBoot: true, RollbackBoot: true,
	}, nil
}
