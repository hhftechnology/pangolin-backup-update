// Package state stores non-secret settings and redacted audit history in the
// controller's private SQLite database. It is not a backup of a Pangolin DB.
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
	"time"
	"unicode"
	"unicode/utf8"

	_ "modernc.org/sqlite"
)

const (
	maxHistory      = 500
	maxRetentionCap = 10000
	schemaVersion   = 21
	applicationID   = 0x50414255 // PABU
	openTimeout     = 5 * time.Second
)

// Settings contains only operator preferences. An empty field means no saved
// override. The API layer is responsible for applying defaults and env locks.
type Settings struct {
	Project         string `json:"project"`
	BackupDirectory string `json:"backupDirectory"`
}

// Entry records a redacted event. Values and credentials are never recorded.
type Entry struct {
	ID      int64  `json:"id"`
	At      string `json:"at"`
	Action  string `json:"action"`
	Subject string `json:"subject,omitempty"`
}

var (
	ErrSettingsChanged    = errors.New("controller settings changed before the save")
	ErrInvalidSettings    = errors.New("settings contain invalid characters or exceed the storage limits")
	ErrInvalidLimit       = errors.New("history limit must be positive")
	ErrIncompatibleSchema = errors.New("state database has an unrecognized or newer schema")
	ErrIntegrity          = errors.New("state database failed its integrity check")
)

type Store struct {
	db           *sql.DB
	historyLimit int
}

// Open initializes or opens one state database. Its directory and ancestors
// must be trusted, and the immediate directory must be private (0700 on Linux).
// The final directory, database, and existing journal files must not be
// symlinks. Do not let untrusted actors replace these paths or import a
// database file into this directory: SQLite reopens sidecar files by path.
func Open(path string) (*Store, error) {
	dsn, err := preparePath(path)
	if err != nil {
		return nil, fmt.Errorf("prepare state path: %w", err)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open state database: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	ctx, cancel := context.WithTimeout(context.Background(), openTimeout)
	defer cancel()
	if err := backupBeforeMigration(ctx, db, path); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	if err := initialize(ctx, db); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return &Store{db: db, historyLimit: maxHistory}, nil
}

func preparePath(path string) (string, error) {
	if path == "" || path == ":memory:" || strings.HasSuffix(path, string(filepath.Separator)) {
		return "", errors.New("a persistent database file is required")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(abs)
	if abs == dir {
		return "", errors.New("database path must be a file")
	}
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", fmt.Errorf("create private state directory: %w", err)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return "", errors.New("state directory must be a real directory with no group or other access")
	}

	for _, name := range []string{abs + "-journal", abs + "-wal", abs + "-shm"} {
		info, err := os.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if !privateRegular(info) {
			return "", errors.New("an existing SQLite sidecar is not a private regular file")
		}
	}
	f, err := os.OpenFile(abs, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	switch {
	case err == nil:
		if err := f.Close(); err != nil {
			return "", fmt.Errorf("close new state database file: %w", err)
		}
	case errors.Is(err, os.ErrExist):
		info, err := os.Lstat(abs)
		if err != nil {
			return "", err
		}
		if !privateRegular(info) {
			return "", errors.New("state database must be a private regular file")
		}
	default:
		return "", fmt.Errorf("create state database file: %w", err)
	}

	uriPath := filepath.ToSlash(abs)
	if !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath
	}
	q := url.Values{
		"mode":          {"rw"},
		"_busy_timeout": {"2000"},
		"_pragma":       {"trusted_schema(OFF)", "foreign_keys(ON)", "temp_store(2)"},
		"_defensive":    {"1"},
		"_txlock":       {"immediate"},
	}
	u := url.URL{Scheme: "file", Path: uriPath, RawQuery: q.Encode()}
	return u.String(), nil
}

func privateRegular(info os.FileInfo) bool {
	return info.Mode().IsRegular() && info.Mode().Perm()&0077 == 0
}

func backupBeforeMigration(ctx context.Context, db *sql.DB, path string) error {
	var application, version int
	if err := db.QueryRowContext(ctx, "PRAGMA application_id").Scan(&application); err != nil {
		return fmt.Errorf("check state database identity before migration: %w", err)
	}
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("check state schema version before migration: %w", err)
	}
	if application != applicationID || version < 1 || version >= schemaVersion {
		return nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.v%d.bak.tmp", abs, version)
	dst := fmt.Sprintf("%s.v%d.bak", abs, version)
	if err := os.Remove(tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("clear stale pre-migration backup temp file: %w", err)
	}
	if info, err := os.Lstat(dst); err == nil && !privateRegular(info) {
		return errors.New("existing pre-migration backup file is not a private regular file")
	}
	if _, err := db.ExecContext(ctx, "VACUUM INTO ?", tmp); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("create pre-migration state backup: %w", err)
	}
	if err := os.Chmod(tmp, 0600); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("secure pre-migration state backup: %w", err)
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("finalize pre-migration state backup: %w", err)
	}
	return nil
}

func initialize(ctx context.Context, db *sql.DB) (resultErr error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin state schema migration: %w", err)
	}
	defer finishTx(tx, &resultErr)
	var application, version int
	if err := tx.QueryRowContext(ctx, "PRAGMA application_id").Scan(&application); err != nil {
		return fmt.Errorf("read state database identity: %w", err)
	}
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("read state schema version: %w", err)
	}
	switch {
	case application == 0 && version == 0:
		var existingObjects int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE name NOT LIKE 'sqlite_%'").Scan(&existingObjects); err != nil {
			return fmt.Errorf("check uninitialized state schema: %w", err)
		}
		if existingObjects != 0 {
			return ErrIncompatibleSchema
		}
		if _, err := tx.ExecContext(ctx, `
			CREATE TABLE settings (
				id INTEGER PRIMARY KEY CHECK(id = 1),
				project TEXT NOT NULL CHECK(length(CAST(project AS BLOB)) <= 128),
				backup_directory TEXT NOT NULL CHECK(length(CAST(backup_directory AS BLOB)) <= 4096)
			) STRICT;
			INSERT INTO settings (id, project, backup_directory) VALUES (1, '', '');
			CREATE TABLE audit_history (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				occurred_at TEXT NOT NULL,
				action TEXT NOT NULL CHECK(action = 'settings_updated')
			) STRICT;
		`); err != nil {
			return fmt.Errorf("create state schema: %w", err)
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA application_id = %d; PRAGMA user_version = 1", applicationID)); err != nil {
			return fmt.Errorf("mark state schema: %w", err)
		}
		version = 1
	case application == applicationID && (version >= 1 && version <= schemaVersion):
		// The schema is already initialized; still validate it before use.
	default:
		return ErrIncompatibleSchema
	}
	if version == 1 {
		if _, err := tx.ExecContext(ctx, inventorySchema); err != nil {
			return fmt.Errorf("create host and domain inventory schema: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "PRAGMA user_version = 2"); err != nil {
			return fmt.Errorf("mark inventory schema: %w", err)
		}
		version = 2
	}
	if version == 2 {
		if _, err := tx.ExecContext(ctx, rehearsalSchema); err != nil {
			return fmt.Errorf("create rehearsal draft schema: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "PRAGMA user_version = 3"); err != nil {
			return fmt.Errorf("mark rehearsal draft schema: %w", err)
		}
		version = 3
	}
	if version == 3 {
		if _, err := tx.ExecContext(ctx, stageArchiveSchema); err != nil {
			return fmt.Errorf("create staged archive schema: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "PRAGMA user_version = 4"); err != nil {
			return fmt.Errorf("mark staged archive schema: %w", err)
		}
		version = 4
	}
	if version == 4 {
		if _, err := tx.ExecContext(ctx, `
			ALTER TABLE stage_archive ADD COLUMN ciphertext_sha256 TEXT CHECK(
				ciphertext_sha256 IS NULL OR
				(status = 'sealed' AND length(ciphertext_sha256) = 64 AND ciphertext_sha256 NOT GLOB '*[^0-9a-f]*')
			);
			PRAGMA user_version = 5;
		`); err != nil {
			return fmt.Errorf("add ciphertext digests to archive history: %w", err)
		}
		version = 5
	}
	if version == 5 {
		if _, err := tx.ExecContext(ctx, archiveProtectionSchema); err != nil {
			return fmt.Errorf("create archive protection schema: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "PRAGMA user_version = 6"); err != nil {
			return fmt.Errorf("mark archive protection schema: %w", err)
		}
		version = 6
	}
	if version == 6 {
		if _, err := tx.ExecContext(ctx, backupAuditSchema); err != nil {
			return fmt.Errorf("extend state audit with backup outcomes: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "PRAGMA user_version = 7"); err != nil {
			return fmt.Errorf("mark backup outcome audit schema: %w", err)
		}
		version = 7
	}
	if version == 7 {
		if _, err := tx.ExecContext(ctx, automaticUpdateSchema); err != nil {
			return fmt.Errorf("initialize automatic update state: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "PRAGMA user_version = 8"); err != nil {
			return fmt.Errorf("mark automatic update schema: %w", err)
		}
		version = 8
	}
	if version == 8 {
		if _, err := tx.ExecContext(ctx, `
			ALTER TABLE stage_archive ADD COLUMN retention_scope TEXT CHECK(
			  retention_scope IS NULL OR (length(retention_scope) = 64 AND retention_scope NOT GLOB '*[^0-9a-f]*')
			);
			PRAGMA user_version = 9;
		`); err != nil {
			return fmt.Errorf("bind new archive reservations to retention scope: %w", err)
		}
		version = 9
	}
	if version == 9 {
		if _, err := tx.ExecContext(ctx, schedulePauseSchema); err != nil {
			return fmt.Errorf("create backup schedule control state: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "PRAGMA user_version = 10"); err != nil {
			return fmt.Errorf("mark backup schedule control schema: %w", err)
		}
		version = 10
	}
	if version == 10 {
		if _, err := tx.ExecContext(ctx, recoveryReceiptSchema); err != nil {
			return fmt.Errorf("create recovery receipt state: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "PRAGMA user_version = 11"); err != nil {
			return fmt.Errorf("mark recovery receipt schema: %w", err)
		}
		version = 11
	}
	if version == 11 {
		if _, err := tx.ExecContext(ctx, updateNoticeSchema); err != nil {
			return fmt.Errorf("enable update notices: %w", err)
		}

		version = 12
	}
	if version == 12 {
		if _, err := tx.ExecContext(ctx, webhookSchema); err != nil {
			return fmt.Errorf("enable webhook cursor schema: %w", err)
		}
		version = 13
	}
	if version == 13 {
		if _, err := tx.ExecContext(ctx, scheduleCadenceSchema); err != nil {
			return fmt.Errorf("enable schedule cadence edits: %w", err)
		}
		version = 14
	}
	if version == 14 {
		if _, err := tx.ExecContext(ctx, quarantineLedgerSchema); err != nil {
			return fmt.Errorf("enable quarantine ledger: %w", err)
		}
		version = 15
	}
	if version == 15 {
		if _, err := tx.ExecContext(ctx, scheduledReplicaSchema); err != nil {
			return fmt.Errorf("enable scheduled secondary vault history: %w", err)
		}
		version = 16
	}
	if version == 16 {
		if _, err := tx.ExecContext(ctx, stateV17Schema); err != nil {
			return fmt.Errorf("upgrade state schema to v17: %w", err)
		}
		version = 17
	}
	if version == 17 {
		if _, err := tx.ExecContext(ctx, stateV18Schema); err != nil {
			return fmt.Errorf("upgrade state schema to v18: %w", err)
		}
		version = 18
	}
	if version == 18 {
		if err := upgradeToV19(ctx, tx); err != nil {
			return err
		}
		version = 19
	}
	if version == 19 {
		if err := upgradeToV20(ctx, tx); err != nil {
			return err
		}
		version = 20
	}
	if version == 20 {
		if err := upgradeToV21(ctx, tx); err != nil {
			return err
		}
	}
	var sessionTable int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM pragma_table_info('operator_sessions') WHERE name IN ('id_hash', 'created_at_ms', 'last_seen_at_ms', 'expires_at_ms')").Scan(&sessionTable); err != nil {
		return fmt.Errorf("verify operator session schema: %w", err)
	}
	if sessionTable != 4 {
		return ErrIncompatibleSchema
	}

	var inventoryTables int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE type='table' AND name IN ('hosts', 'domains', 'rehearsal_draft', 'stage_archive', 'stage_archive_protection', 'automatic_update', 'schedule_pause', 'pending_recovery_challenge', 'latest_recovery_receipt', 'webhook_cursor', 'archive_quarantine_ledger', 'scheduled_archive_replicas', 'manual_stage_control', 'rescue_jobs', 'observations', 'cutover_approvals', 'webhook_outbox')").Scan(&inventoryTables); err != nil {
		return fmt.Errorf("verify inventory schema: %w", err)
	}
	if inventoryTables != 17 {
		return ErrIncompatibleSchema
	}
	var expectedCols int
	if err := tx.QueryRowContext(ctx, `
	 SELECT
	  (SELECT count(*) FROM pragma_table_info('hosts') WHERE name IN ('revision', 'stack_path')) +
	  (SELECT count(*) FROM pragma_table_info('domains') WHERE name = 'revision') +
	  (SELECT count(*) FROM pragma_table_info('stage_archive') WHERE name IN ('seq', 'substatus', 'reviewed_at', 'failure')) +
	  (SELECT count(*) FROM pragma_table_info('audit_history') WHERE name = 'subject') +
	  (SELECT count(*) FROM pragma_table_info('schedule_pause') WHERE name = 'boot_at_ms')
	`).Scan(&expectedCols); err != nil {
		return fmt.Errorf("verify state table columns: %w", err)
	}
	if expectedCols != 9 {
		return ErrIncompatibleSchema
	}
	var dangling int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM (SELECT * FROM pragma_foreign_key_check LIMIT 1)").Scan(&dangling); err != nil {
		return fmt.Errorf("verify inventory references: %w", err)
	}
	if dangling != 0 {
		return ErrIntegrity
	}
	var health string
	if err := tx.QueryRowContext(ctx, "PRAGMA quick_check(1)").Scan(&health); err != nil {
		return fmt.Errorf("verify state database files: %w", err)
	}
	if health != "ok" {
		return ErrIntegrity
	}
	if _, err := getSettings(ctx, tx); err != nil {
		return err
	}
	var auditRows int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM (SELECT id, occurred_at, action, subject FROM audit_history LIMIT ?)", maxRetentionCap+1).Scan(&auditRows); err != nil {
		return fmt.Errorf("validate state audit schema: %w", err)
	}
	if auditRows > maxRetentionCap {
		return ErrIntegrity
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit state schema: %w", err)
	}
	return nil
}

func (s *Store) Close() error { return s.db.Close() }

type rowQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func getSettings(ctx context.Context, q rowQuerier) (Settings, error) {
	var settings Settings
	if err := q.QueryRowContext(ctx, "SELECT project, backup_directory FROM settings WHERE id = 1").Scan(&settings.Project, &settings.BackupDirectory); err != nil {
		return Settings{}, fmt.Errorf("read saved settings: %w", err)
	}
	if !validPreferences(settings) {
		return Settings{}, ErrIntegrity
	}
	return settings, nil
}

func (s *Store) Get(ctx context.Context) (Settings, error) {
	return getSettings(ctx, s.db)
}

func validPreferences(settings Settings) bool {
	return validPreference(settings.Project, 128) && validPreference(settings.BackupDirectory, 4096)
}

func validPreference(value string, maxBytes int) bool {
	if len(value) > maxBytes || !utf8.ValidString(value) {
		return false
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// Put stores changed settings and adds exactly one audit entry atomically.
// Values are not part of the audit table. A no-op does not add a history row.
func (s *Store) Put(ctx context.Context, settings Settings) (bool, error) {
	return s.putSettings(ctx, nil, settings)
}

// PutIfUnchanged compares the raw settings inside the same transaction that
// updates them and writes the audit event.
func (s *Store) PutIfUnchanged(ctx context.Context, expected, settings Settings) (bool, error) {
	return s.putSettings(ctx, &expected, settings)
}

func (s *Store) putSettings(ctx context.Context, expected *Settings, settings Settings) (changed bool, resultErr error) {
	if !validPreferences(settings) {
		return false, ErrInvalidSettings
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin settings update: %w", err)
	}
	defer finishTx(tx, &resultErr)

	previous, err := getSettings(ctx, tx)
	if err != nil {
		return false, err
	}
	if expected != nil && previous != *expected {
		return false, ErrSettingsChanged
	}
	changed = previous != settings
	if changed {
		if _, err := tx.ExecContext(ctx, "UPDATE settings SET project = ?, backup_directory = ? WHERE id = 1", settings.Project, settings.BackupDirectory); err != nil {
			return false, fmt.Errorf("save settings: %w", err)
		}
		if err := s.writeAudit(ctx, tx, "settings_updated"); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit settings transaction: %w", err)
	}
	return changed, nil
}

func finishTx(tx *sql.Tx, resultErr *error) {
	if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
		*resultErr = errors.Join(*resultErr, fmt.Errorf("roll back state transaction: %w", err))
	}
}

// History returns newest entries first. limit must be positive and is capped
// at the persistent retention limit.
func (s *Store) History(ctx context.Context, limit int) (entries []Entry, resultErr error) {
	if limit <= 0 {
		return nil, ErrInvalidLimit
	}
	limit = min(limit, s.auditLimit())
	rows, err := s.db.QueryContext(ctx, "SELECT id, occurred_at, action, subject FROM audit_history ORDER BY id DESC LIMIT ?", limit)
	if err != nil {
		return nil, fmt.Errorf("list audit history: %w", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			entries = nil
			resultErr = errors.Join(resultErr, fmt.Errorf("close audit history: %w", err))
		}
	}()
	entries = make([]Entry, 0)
	for rows.Next() {
		var entry Entry
		if err := rows.Scan(&entry.ID, &entry.At, &entry.Action, &entry.Subject); err != nil {
			return nil, fmt.Errorf("read an audit event: %w", err)
		}
		entries = append(entries, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read audit history: %w", err)
	}
	return entries, nil
}
