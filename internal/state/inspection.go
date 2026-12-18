package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// InspectOffline checks an existing, quiescent controller database without
// opening its write path. A SQLite sidecar means the controller should be
// stopped before inspecting; an immutable SQLite connection ignores journals.
func InspectOffline(ctx context.Context, path string) (resultErr error) {
	abs, err := filepath.Abs(path)
	if err != nil || path == "" || path == ":memory:" || strings.HasSuffix(path, string(filepath.Separator)) {
		return errors.New("a persistent controller database file is required")
	}
	dir := filepath.Dir(abs)
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errors.New("controller state directory is missing or not private")
	}
	before, err := os.Lstat(abs)
	if err != nil || !privateRegular(before) {
		return errors.New("controller state file is missing or not private")
	}
	checkSidecars := func() error {
		for _, suffix := range []string{"-journal", "-wal", "-shm"} {
			if _, err := os.Lstat(abs + suffix); !errors.Is(err, os.ErrNotExist) {
				return errors.New("stop the controller before inspecting SQLite state with sidecar files")
			}
		}
		return nil
	}
	if err := checkSidecars(); err != nil {
		return err
	}
	uriPath := filepath.ToSlash(abs)
	if !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath
	}
	params := url.Values{
		"mode":      {"ro"},
		"immutable": {"1"},
		"_pragma":   {"trusted_schema(OFF)", "query_only(ON)", "temp_store(2)"},
	}
	u := url.URL{Scheme: "file", Path: uriPath, RawQuery: params.Encode()}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return errors.New("could not open controller state read-only")
	}
	defer func() { resultErr = errors.Join(resultErr, db.Close()) }()
	db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(ctx, openTimeout)
	defer cancel()
	var application, version int
	if err := db.QueryRowContext(ctx, "PRAGMA application_id").Scan(&application); err != nil {
		return errors.New("could not read controller database identity")
	}
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return errors.New("could not read controller database schema version")
	}
	if application != applicationID || version < 1 || version > schemaVersion {
		return ErrIncompatibleSchema
	}
	if version != schemaVersion {
		return fmt.Errorf("controller database requires migration (schema %d; expected %d)", version, schemaVersion)
	}
	var check string
	if err := db.QueryRowContext(ctx, "PRAGMA quick_check(1)").Scan(&check); err != nil || check != "ok" {
		return ErrIntegrity
	}
	if _, err := getSettings(ctx, db); err != nil {
		return errors.New("could not read controller settings from existing state")
	}
	if err := checkSidecars(); err != nil {
		return err
	}
	after, err := os.Lstat(abs)
	if err != nil || !os.SameFile(before, after) || before.Size() != after.Size() ||
		before.Mode() != after.Mode() || !before.ModTime().Equal(after.ModTime()) {
		return errors.New("controller database changed during inspection; stop the controller and retry")
	}
	return nil
}
