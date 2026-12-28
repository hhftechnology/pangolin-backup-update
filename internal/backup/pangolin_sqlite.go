package backup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"modernc.org/sqlite"
)

const (
	pangolinSQLiteRelative = "config/db/db.sqlite"
	pangolinSQLiteMaxBytes = 64 << 20
	pangolinSQLiteDeadline = 15 * time.Second
)

type sqliteBackupSource interface {
	NewBackup(string) (*sqlite.Backup, error)
}

// StagePangolinSQLite creates a new private tree containing only a consistent
// SQLite snapshot at Pangolin's documented path. This is a local operator
// command for a confirmed SQLite deployment, not a full stack backup.
// The operator must control the source's parent paths and use a read-only
// source mount when the writer is active. Never use immutable=1 on a live DB.
func StagePangolinSQLite(ctx context.Context, composeRoot, destination string) error {
	return StagePangolinSQLiteWithLimit(ctx, composeRoot, destination, pangolinSQLiteMaxBytes)
}

// StagePangolinSQLiteWithLimit captures a consistent Pangolin SQLite snapshot
// bounded by maxBytes (default 64 MiB) with SQLITE_BUSY retry/backoff and
// standalone integrity verification (M-8, M-9, B-11).
func StagePangolinSQLiteWithLimit(ctx context.Context, composeRoot, destination string, maxBytes int64) (resultErr error) {
	if runtime.GOOS != "linux" {
		return errors.ErrUnsupported
	}
	if maxBytes <= 0 {
		maxBytes = pangolinSQLiteMaxBytes
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, pangolinSQLiteDeadline)
		defer cancel()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	root, err := canonicalDirectory(composeRoot, false)
	if err != nil {
		return errors.New("expected a trusted, canonical Pangolin Compose directory")
	}
	dest, err := filepath.Abs(destination)
	if err != nil || !filepath.IsAbs(destination) || dest != destination {
		return errors.New("expected an absolute, normalized destination")
	}
	parent, err := canonicalDirectory(filepath.Dir(dest), true)
	if err != nil {
		return errors.New("snapshot destination parent must be a private canonical directory")
	}
	if rel, err := filepath.Rel(root, parent); err != nil || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))) {
		return errors.New("snapshot destination must be outside the source Compose tree")
	}
	if err := requireAbsent(dest); err != nil {
		return err
	}
	source := filepath.Join(root, filepath.FromSlash(pangolinSQLiteRelative))
	if err := validateSQLiteSourceWithLimit(source, maxBytes); err != nil {
		return err
	}

	stage, err := os.MkdirTemp(parent, ".pabu-sqlite-")
	if err != nil {
		return fmt.Errorf("create private SQLite stage: %w", err)
	}
	published := false
	defer func() {
		if !published {
			resultErr = errors.Join(resultErr, os.RemoveAll(stage))
		}
	}()
	snapshot := filepath.Join(stage, filepath.FromSlash(pangolinSQLiteRelative))
	if err := os.MkdirAll(filepath.Dir(snapshot), 0700); err != nil {
		return fmt.Errorf("create private database directory: %w", err)
	}
	out, err := os.OpenFile(snapshot, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return fmt.Errorf("reserve private snapshot: %w", err)
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("close private snapshot reservation: %w", err)
	}
	if err := copySQLiteSnapshotWithRetry(ctx, source, snapshot, maxBytes); err != nil {
		return err
	}
	if err := verifyStandaloneSQLite(ctx, snapshot); err != nil {
		return err
	}
	for _, directory := range []string{filepath.Dir(snapshot), filepath.Join(stage, "config")} {
		if err := syncDirectory(directory); err != nil {
			return fmt.Errorf("sync SQLite snapshot directory: %w", err)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	published, err = publishSyncedTree(stage, dest)
	return err
}

func canonicalDirectory(name string, private bool) (string, error) {
	if !filepath.IsAbs(name) || name == filepath.VolumeName(name)+string(filepath.Separator) || filepath.Clean(name) != name {
		return "", errors.New("expected a normalized absolute subdirectory")
	}
	resolved, err := filepath.EvalSymlinks(name)
	if err != nil || resolved != name {
		return "", errors.New("directory path must be symlink-free")
	}
	info, err := os.Lstat(name)
	if err != nil || !info.IsDir() || (private && info.Mode().Perm()&0077 != 0) {
		return "", errors.New("directory is unavailable or not private")
	}
	return resolved, nil
}

func validateSQLiteSource(name string) error {
	return validateSQLiteSourceWithLimit(name, pangolinSQLiteMaxBytes)
}

func validateSQLiteSourceWithLimit(name string, maxBytes int64) error {
	if maxBytes <= 0 {
		maxBytes = pangolinSQLiteMaxBytes
	}
	if _, err := canonicalDirectory(filepath.Dir(name), false); err != nil {
		return errors.New("expected a canonical Pangolin SQLite directory")
	}
	info, err := os.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 100 {
		return errors.New("expected a regular Pangolin SQLite database within the snapshot limit")
	}
	if info.Size() > maxBytes {
		return fmt.Errorf("the Pangolin SQLite database is larger than the snapshot limit: %w", ErrSizeLimit)
	}
	f, err := os.Open(name)
	if err != nil {
		return errors.New("cannot open Pangolin SQLite database")
	}
	opened, statErr := f.Stat()
	if statErr != nil || !os.SameFile(info, opened) {
		return errors.Join(errors.New("SQLite source changed while opening"), f.Close())
	}
	var header [100]byte
	_, err = io.ReadFull(f, header[:])
	if err := errors.Join(err, f.Close()); err != nil || string(header[:16]) != "SQLite format 3\x00" {
		return errors.New("source is not an ordinary SQLite database")
	}
	wal := header[18] == 2 || header[19] == 2
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		sidecar, err := os.Lstat(name + suffix)
		if errors.Is(err, fs.ErrNotExist) && (!wal || suffix == "-journal") {
			continue
		}
		if err != nil || !sidecar.Mode().IsRegular() {
			return errors.New("SQLite sidecars must be regular; WAL capture needs existing WAL and SHM files")
		}
	}
	return nil
}

func sqliteSnapshotURI(path, mode string) string {
	query := url.Values{"mode": {mode}, "_pragma": {"trusted_schema(OFF)", "busy_timeout(250)"}}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: query.Encode()}
	return u.String()
}

func copySQLiteSnapshotWithRetry(ctx context.Context, source, destination string, maxBytes int64) error {
	backoffs := []time.Duration{80 * time.Millisecond, 200 * time.Millisecond, 450 * time.Millisecond, 900 * time.Millisecond}
	var lastErr error
	for attempt := 0; attempt <= len(backoffs); attempt++ {
		if attempt > 0 {
			timer := time.NewTimer(backoffs[attempt-1])
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
			_ = os.Remove(destination)
			f, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
			if err != nil {
				return err
			}
			_ = f.Close()
		}
		lastErr = copySQLiteSnapshot(ctx, source, destination, maxBytes)
		if lastErr == nil || !isSQLiteBusy(lastErr) {
			return lastErr
		}
	}
	return lastErr
}

func isSQLiteBusy(err error) bool {
	var sqErr *sqlite.Error
	if errors.As(err, &sqErr) {
		code := sqErr.Code() & 0xff
		return code == 5 || code == 6 // SQLITE_BUSY or SQLITE_LOCKED
	}
	return err != nil && (strings.Contains(err.Error(), "SQLITE_BUSY") || strings.Contains(err.Error(), "database is locked"))
}

func copySQLiteSnapshot(ctx context.Context, source, destination string, maxBytes int64) (resultErr error) {
	db, err := sql.Open("sqlite", sqliteSnapshotURI(source, "ro"))
	if err != nil {
		return fmt.Errorf("open SQLite snapshot source: %w", err)
	}
	defer func() { resultErr = errors.Join(resultErr, db.Close()) }()
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("connect read-only SQLite source: %w", err)
	}
	defer func() { resultErr = errors.Join(resultErr, conn.Close()) }()
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return fmt.Errorf("start SQLite snapshot read: %w", err)
	}
	defer func() {
		if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			resultErr = errors.Join(resultErr, fmt.Errorf("close SQLite snapshot read: %w", err))
		}
	}()
	// Pin the source snapshot and validate its actual capacity, including
	// pages visible only through WAL, before the destination receives bytes.
	var size, count int64
	if err := tx.QueryRowContext(ctx, "PRAGMA main.page_size").Scan(&size); err != nil {
		return fmt.Errorf("read SQLite page size: %w", err)
	}
	if err := tx.QueryRowContext(ctx, "PRAGMA main.page_count").Scan(&count); err != nil {
		return fmt.Errorf("read SQLite page count: %w", err)
	}
	if size <= 0 || count <= 0 || count > maxBytes/size {
		return fmt.Errorf("SQLite snapshot exceeds its page budget: %w", ErrSizeLimit)
	}
	dst := sqliteSnapshotURI(destination, "rw")
	return conn.Raw(func(raw any) (result error) {
		source, ok := raw.(sqliteBackupSource)
		if !ok {
			return errors.New("SQLite driver has no online backup API")
		}
		capture, err := source.NewBackup(dst)
		if err != nil {
			return fmt.Errorf("prepare SQLite online backup: %w", err)
		}
		defer func() { result = errors.Join(result, capture.Finish()) }()
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			more, err := capture.Step(128)
			if err != nil {
				return fmt.Errorf("copy SQLite snapshot pages: %w", err)
			}
			if !more {
				return nil
			}
		}
	})
}

// VerifyManagedSQLite validates a completed remote snapshot before encryption.
func VerifyManagedSQLite(ctx context.Context, path string) error {
	if err := validateSQLiteSource(path); err != nil {
		return err
	}
	return verifyStandaloneSQLite(ctx, path)
}

func verifyStandaloneSQLite(ctx context.Context, path string) error {
	db, err := sql.Open("sqlite", sqliteSnapshotURI(path, "rw"))
	if err != nil {
		return fmt.Errorf("open staged SQLite snapshot: %w", err)
	}
	var mode, integrity string
	var freelist int64
	err = db.QueryRowContext(ctx, "PRAGMA journal_mode = DELETE").Scan(&mode)
	if err == nil {
		err = db.QueryRowContext(ctx, "PRAGMA integrity_check(1)").Scan(&integrity)
	}
	if err == nil {
		_ = db.QueryRowContext(ctx, "PRAGMA freelist_count").Scan(&freelist)
	}
	compactPath := path + ".compact"
	compacted := false
	if err == nil && mode == "delete" && integrity == "ok" && freelist > 16 {
		if _, vacErr := db.ExecContext(ctx, "VACUUM INTO ?", compactPath); vacErr == nil {
			compacted = true
		} else {
			_ = os.Remove(compactPath)
		}
	}
	if err := errors.Join(err, db.Close()); err != nil {
		_ = os.Remove(compactPath)
		return fmt.Errorf("check standalone SQLite snapshot: %w", err)
	}
	if mode != "delete" || integrity != "ok" {
		_ = os.Remove(compactPath)
		return errors.New("staged SQLite snapshot failed its standalone integrity check")
	}
	if compacted {
		if err := os.Chmod(compactPath, 0600); err == nil {
			if err := os.Rename(compactPath, path); err != nil {
				_ = os.Remove(compactPath)
			}
		} else {
			_ = os.Remove(compactPath)
		}
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(path + suffix); !errors.Is(err, fs.ErrNotExist) {
			return errors.New("staged SQLite snapshot still has a sidecar")
		}
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("open verified SQLite snapshot for sync: %w", err)
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return fmt.Errorf("sync verified SQLite snapshot: %w", err)
	}
	return nil
}
