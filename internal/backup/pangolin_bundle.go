package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// StagePangolinBundle combines a consistent Pangolin SQLite capture with
// already-prepared immutable recovery files. It never reads a second live
// database. workspace must be new, private, and controlled by this operation.
func StagePangolinBundle(ctx context.Context, sqliteSource, prepared, workspace string, limits Limits) (string, error) {
	if err := limits.validate(); err != nil {
		return "", err
	}
	snapshot := filepath.Join(workspace, "sqlite")
	if err := StagePangolinSQLiteWithLimit(ctx, sqliteSource, snapshot, limits.MaxBytes); err != nil {
		return "", fmt.Errorf("capture Pangolin database: %w", err)
	}
	native := filepath.FromSlash(pangolinSQLiteRelative)
	db, err := os.Stat(filepath.Join(snapshot, native))
	if err != nil {
		return "", fmt.Errorf("inspect captured database size: %w", err)
	}
	// The prepared stage already contains config/. Leave room for db/ and db.sqlite.
	limits.MaxBytes -= db.Size()
	limits.MaxFiles -= 2
	if err := limits.validate(); err != nil {
		return "", fmt.Errorf("captured database exceeds the recovery bundle budget: %w", ErrSizeLimit)
	}
	// Reuse the bounded no-link archive pipeline to copy the operator's
	// prepared files. The cleartext stream stays in memory; no tarball is saved.
	stage := filepath.Join(workspace, "bundle")
	manifest, err := copyPreparedBundle(ctx, prepared, stage, limits)
	if err != nil {
		return "", fmt.Errorf("copy prepared recovery files: %w", err)
	}
	if err := checkPreparedManifest(manifest); err != nil {
		return "", err
	}
	databaseDir := filepath.Join(stage, filepath.Dir(native))
	if err := os.Mkdir(databaseDir, 0700); err != nil {
		return "", fmt.Errorf("reserve Pangolin database directory: %w", err)
	}
	if err := os.Rename(filepath.Join(snapshot, native), filepath.Join(stage, native)); err != nil {
		return "", fmt.Errorf("include captured Pangolin database: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return stage, nil
}

func copyPreparedBundle(ctx context.Context, source, destination string, limits Limits) (Manifest, error) {
	r, w := io.Pipe()
	done := make(chan error, 1)
	go func() {
		_, err := Create(cancelWriter{ctx, w}, source, limits)
		done <- errors.Join(err, w.CloseWithError(err))
	}()
	manifest, restoreErr := Restore(r, destination, limits)
	closeErr := r.CloseWithError(restoreErr)
	return manifest, errors.Join(restoreErr, closeErr, <-done)
}

func checkPreparedManifest(m Manifest) error {
	for _, entry := range m.Entries {
		// A static DB must not be substituted for the live-consistent snapshot;
		// skip nothing silently. Other databases must have been staged offline.
		if entry.Path == "config/db" || strings.HasPrefix(entry.Path, "config/db/") ||
			strings.HasSuffix(entry.Path, "-wal") || strings.HasSuffix(entry.Path, "-shm") ||
			strings.HasSuffix(entry.Path, "-journal") {
			return errors.New("prepared files must not contain Pangolin's database or database sidecars")
		}
	}
	return checkComposeFiles(m)
}

func checkComposeFiles(m Manifest) error {
	compose, config := 0, false
	for _, entry := range m.Entries {
		switch entry.Path {
		case "compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml":
			if entry.Directory || entry.Size <= 0 {
				return errors.New("prepared Compose file must be a nonempty regular file")
			}
			compose++
		case "config/config.yml":
			config = !entry.Directory && entry.Size > 0
		}
	}
	if compose != 1 || !config {
		return errors.New("recovery files require exactly one Compose file and config/config.yml")
	}
	return nil
}

// SweepStageWorkspaces removes leftover private temporary capture or restore
// workspaces in stageDir from a prior crashed controller or worker process (B-8).
func SweepStageWorkspaces(stageDir string) (int, error) {
	if stageDir == "" {
		return 0, nil
	}
	if _, err := canonicalDirectory(stageDir, true); err != nil {
		return 0, nil
	}
	entries, err := os.ReadDir(stageDir)
	if err != nil {
		return 0, err
	}
	removed := 0
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".pabu-capture-") ||
			strings.HasPrefix(name, ".pabu-sqlite-") ||
			strings.HasPrefix(name, ".pabu-restore-") ||
			strings.HasPrefix(name, ".pabu-rescue-") {
			if err := os.RemoveAll(filepath.Join(stageDir, name)); err != nil {
				return removed, err
			}
			removed++
		}
	}
	return removed, nil
}
