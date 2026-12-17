package backup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"runtime"
	"time"
)

// PreparePangolinRescue restores a supported Pangolin SQLite bundle into a
// new private directory after validating the encrypted stream, required
// files and SQLite integrity. It never evaluates Compose, starts services,
// connects to a destination host or reuses an existing directory.
func PreparePangolinRescue(ctx context.Context, src io.Reader, destination string, limits Limits, identity, expected string) (Manifest, error) {
	if runtime.GOOS != "linux" {
		return Manifest{}, errors.ErrUnsupported
	}
	if expected == "" {
		return Manifest{}, errors.New("a trusted encrypted archive SHA-256 is required for rescue")
	}
	if !filepath.IsAbs(destination) || filepath.Clean(destination) != destination {
		return Manifest{}, errors.New("rescue destination must be an absolute normalized path")
	}
	if _, err := canonicalDirectory(filepath.Dir(destination), true); err != nil {
		return Manifest{}, errors.New("rescue destination parent must be private and symlink-free")
	}
	if err := limits.validate(); err != nil {
		return Manifest{}, err
	}
	r, failure, err := openWithDigest(src, identity, expected)
	if err != nil {
		return Manifest{}, err
	}
	m, err := restoreChecked(r, destination, limits, func(stage string, manifest Manifest) error {
		return checkRescueBundle(ctx, stage, manifest)
	})
	return m, failure(err)
}

func checkRescueBundle(ctx context.Context, stage string, manifest Manifest) error {
	if err := checkComposeFiles(manifest); err != nil {
		return err
	}
	database := filepath.Join(stage, filepath.FromSlash(pangolinSQLiteRelative))
	if err := validateSQLiteSource(database); err != nil {
		return errors.New("rescue requires a regular Pangolin SQLite snapshot in config/db/db.sqlite")
	}
	for _, entry := range manifest.Entries {
		switch entry.Path {
		case pangolinSQLiteRelative + "-wal", pangolinSQLiteRelative + "-shm", pangolinSQLiteRelative + "-journal":
			return errors.New("rescue requires a standalone Pangolin SQLite snapshot")
		}
	}
	return checkSQLiteIntegrity(ctx, database)
}

func checkSQLiteIntegrity(ctx context.Context, database string) (resultErr error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	db, err := sql.Open("sqlite", sqliteSnapshotURI(database, "ro"))
	if err != nil {
		return fmt.Errorf("open rescue database read-only: %w", err)
	}
	defer func() { resultErr = errors.Join(resultErr, db.Close()) }()
	var integrity string
	if err := db.QueryRowContext(ctx, "PRAGMA quick_check(1)").Scan(&integrity); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("could not check rescue database integrity")
	}
	if integrity != "ok" {
		return errors.New("the rescue database failed its integrity check")
	}
	return ctx.Err()
}
