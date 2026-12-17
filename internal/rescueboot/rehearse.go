package rescueboot

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
	"github.com/hhftechnology/pangolin-backup-update/internal/serviceinventory"
)

type Rehearsal struct {
	ArchiveSHA256                string `json:"archiveSha256"`
	SourceImage                  string `json:"sourceImage"`
	TargetImage                  string `json:"targetImage"`
	SourceBoot                   bool   `json:"sourceBoot"`
	TargetBoot                   bool   `json:"targetBoot"`
	CandidateAttempted           bool   `json:"candidateAttempted"`
	RollbackBoot                 bool   `json:"rollbackBoot"`
	RollbackAttempted            bool   `json:"rollbackAttempted"`
	CandidateUsedWorkingDatabase bool   `json:"candidateUsedWorkingDatabase"`
	RollbackUsedFreshSnapshot    bool   `json:"rollbackUsedFreshSnapshot"`
	CanApply                     bool   `json:"canApply"`
}

type rehearsalBoot func(context.Context, string, string, string) (Report, error)

// SQLiteUpdateScope is the exact local source and the two pinned image identities.
type SQLiteUpdateScope struct {
	Container     string `json:"container"`
	ContainerID   string `json:"containerId"`
	SourceImage   string `json:"sourceImage"`
	SourceImageID string `json:"sourceImageId"`
	TargetImage   string `json:"targetImage"`
	TargetImageID string `json:"targetImageId"`
}

func rehearsalHost() error {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" || os.Geteuid() == 0 {
		return errors.New("isolated rehearsal requires Linux amd64 and a non-root Docker operator")
	}
	return nil
}

// ObserveSQLiteUpdate reads only the single enrolled source and the fixed local image pins.
func ObserveSQLiteUpdate(ctx context.Context, enrollment []byte) (_ SQLiteUpdateScope, resultErr error) {
	if err := rehearsalHost(); err != nil {
		return SQLiteUpdateScope{}, err
	}
	docker, err := rescueDocker()
	if err != nil {
		return SQLiteUpdateScope{}, err
	}
	conf, err := os.MkdirTemp("/tmp", "pabu-update-inspect-")
	if err != nil {
		return SQLiteUpdateScope{}, fmt.Errorf("create private Docker inspection configuration: %w", err)
	}
	defer func() { resultErr = errors.Join(resultErr, os.RemoveAll(conf)) }()
	engine := localDocker{bin: docker, conf: conf}
	localID := func(pin string) (string, error) {
		data, err := engine.call(ctx, "image", "inspect", "--format", "{{.Id}} {{.Os}} {{.Architecture}}", "--", pin)
		fields := strings.Fields(string(data))
		if err != nil || len(fields) != 3 || !validRehearsalImageID(fields[0]) || fields[1] != "linux" || fields[2] != "amd64" {
			return "", errors.New("a required pinned linux/amd64 image is unavailable locally")
		}
		return fields[0], nil
	}
	source, err := localID(previousImage)
	if err != nil {
		return SQLiteUpdateScope{}, err
	}
	target, err := localID(Image)
	if err != nil {
		return SQLiteUpdateScope{}, err
	}
	report, err := serviceinventory.RunLocal(ctx, enrollment)
	if err != nil {
		return SQLiteUpdateScope{}, err
	}
	return buildSQLiteScope(report, source, target)
}

func validRehearsalImageID(id string) bool {
	return strings.HasPrefix(id, "sha256:") && digestPattern.MatchString(strings.TrimPrefix(id, "sha256:"))
}

func buildSQLiteScope(report serviceinventory.Report, source, target string) (SQLiteUpdateScope, error) {
	if len(report.Services) != 1 || source == target || !validRehearsalImageID(source) || !validRehearsalImageID(target) {
		return SQLiteUpdateScope{}, errors.New("rehearsal requires one enrolled source and distinct pinned image identities")
	}
	item := report.Services[0]
	if item.State != "running" || !serviceinventory.ValidContainerID(item.ContainerID) || item.ImageID != source {
		return SQLiteUpdateScope{}, errors.New("the enrolled source is not running the exact pinned Pangolin source image")
	}
	return SQLiteUpdateScope{Container: item.Container, ContainerID: item.ContainerID,
		SourceImage: previousImage, SourceImageID: source, TargetImage: Image, TargetImageID: target}, nil
}

// RehearseSQLiteUpdate boots the source and candidate against the same working
// SQLite tree, then proves a restored pre-update copy with the pinned source.
func RehearseSQLiteUpdate(ctx context.Context, archive io.ReadSeeker, identity, archiveDigest, accountDigest string, scope SQLiteUpdateScope) (_ Rehearsal, resultErr error) {
	if err := rehearsalHost(); err != nil {
		return Rehearsal{}, err
	}
	if scope.SourceImage != previousImage || scope.TargetImage != Image || scope.SourceImageID == scope.TargetImageID ||
		!validRehearsalImageID(scope.SourceImageID) || !validRehearsalImageID(scope.TargetImageID) {
		return Rehearsal{}, errors.New("rehearsal requires both exact pinned image identities")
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
		id := scope.SourceImageID
		if image == Image {
			id = scope.TargetImageID
		}
		proof, err := bootConfig(ctx, docker, work, config, database, archiveDigest, accountDigest, id)
		if err == nil && proof.Image == id {
			proof.Image = image
		}
		return proof, err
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
	result := Rehearsal{ArchiveSHA256: archiveDigest, SourceImage: previousImage, TargetImage: Image}
	working := filepath.Join(work, "configuration")
	database, err := stageConfig(baseline, working)
	if err != nil {
		return result, err
	}
	if err := boot(working, database, previousImage); err != nil {
		return result, fmt.Errorf("source boot did not pass: %w", err)
	}
	result.SourceBoot = true
	result.CandidateAttempted = true
	targetErr := boot(working, database, Image)
	result.TargetBoot = targetErr == nil
	result.CandidateUsedWorkingDatabase = result.TargetBoot
	rollback := filepath.Join(work, "rollback")
	database, err = stageConfig(baseline, rollback)
	if err == nil {
		result.RollbackAttempted = true
		err = boot(rollback, database, previousImage)
	}
	if err != nil {
		return result, errors.Join(targetErr, fmt.Errorf("rollback boot did not pass: %w", err))
	}
	result.RollbackBoot = true
	result.RollbackUsedFreshSnapshot = true
	if targetErr != nil {
		return result, fmt.Errorf("target boot did not pass; the isolated rollback boot passed: %w", targetErr)
	}
	return result, nil
}
