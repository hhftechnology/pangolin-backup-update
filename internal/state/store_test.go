package state

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const v17DowngradeSQL = `
 DROP TABLE manual_stage_control;
 DROP TABLE rescue_jobs;
 DROP TABLE observations;
 DROP TABLE cutover_approvals;
 DROP TABLE webhook_outbox;
 ALTER TABLE hosts DROP COLUMN stack_path;
 ALTER TABLE hosts DROP COLUMN revision;
 ALTER TABLE domains DROP COLUMN revision;
 ALTER TABLE stage_archive DROP COLUMN seq;
 ALTER TABLE stage_archive DROP COLUMN substatus;
 ALTER TABLE stage_archive DROP COLUMN reviewed_at;
 ALTER TABLE schedule_pause DROP COLUMN boot_at_ms;
 ALTER TABLE audit_history DROP COLUMN subject;
`

func privateTempDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "private-state")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func openTestStore(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return s
}

func put(t *testing.T, s *Store, settings Settings, changed bool) {
	t.Helper()
	got, err := s.Put(t.Context(), settings)
	if err != nil || got != changed {
		t.Fatalf("Put = (%t, %v), want (%t, nil)", got, err, changed)
	}
}

func get(t *testing.T, s *Store, want Settings) {
	t.Helper()
	got, err := s.Get(t.Context())
	if err != nil || got != want {
		t.Fatalf("Get = (%#v, %v), want (%#v, nil)", got, err, want)
	}
}

func TestPersistAndAuditRedaction(t *testing.T) {
	t.Parallel()
	// The URI characters are ordinary filename text, not SQLite DSN options.
	path := filepath.Join(privateTempDir(t), "private", "state#case.sqlite")
	s := openTestStore(t, path)
	get(t, s, Settings{})
	history, err := s.History(t.Context(), 10)
	if err != nil || history == nil || len(history) != 0 {
		t.Fatalf("initial History = %#v, %v", history, err)
	}
	info, err := os.Stat(filepath.Dir(path))
	if err != nil || info.Mode().Perm() != 0700 {
		t.Fatalf("private directory permission check: %v, %v", info, err)
	}
	info, err = os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("private DB permission check: %v, %v", info, err)
	}
	var mode, schema, application int
	if err := s.db.QueryRowContext(t.Context(), "PRAGMA trusted_schema").Scan(&mode); err != nil || mode != 0 {
		t.Fatalf("trusted_schema = %d, %v; want disabled", mode, err)
	}
	if err := s.db.QueryRowContext(t.Context(), "PRAGMA user_version").Scan(&schema); err != nil || schema != schemaVersion {
		t.Fatalf("schema = %d, %v", schema, err)
	}
	if err := s.db.QueryRowContext(t.Context(), "PRAGMA application_id").Scan(&application); err != nil || application != applicationID {
		t.Fatalf("application = %d, %v", application, err)
	}

	settings := Settings{Project: "example-operator-project", BackupDirectory: "/mnt/Example's Backup Folder"}
	put(t, s, settings, true)
	put(t, s, settings, false)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openTestStore(t, path)
	get(t, s, settings)
	history, err = s.History(t.Context(), 10)
	if err != nil || len(history) != 1 || history[0].ID != 1 || history[0].Action != "settings_updated" {
		t.Fatalf("persisted history = %#v, %v", history, err)
	}
	if at, err := time.Parse(time.RFC3339Nano, history[0].At); err != nil || at.Location() != time.UTC {
		t.Fatalf("audit timestamp = %q, %v", history[0].At, err)
	}
	raw, err := json.Marshal(history)
	if err != nil || strings.Contains(string(raw), settings.Project) || strings.Contains(string(raw), settings.BackupDirectory) {
		t.Fatalf("history contains a settings value or cannot be encoded, error = %v", err)
	}
	put(t, s, Settings{}, true)
	get(t, s, Settings{})
	put(t, s, Settings{}, false)
	history, err = s.History(t.Context(), 1)
	if err != nil || len(history) != 1 || history[0].ID != 2 {
		t.Fatalf("latest history = %#v, %v", history, err)
	}
}

func TestHistoryRetentionPersistent(t *testing.T) {
	t.Parallel()
	path := filepath.Join(privateTempDir(t), "state.sqlite")
	s := openTestStore(t, path)
	const writes = maxHistory + 5
	for n := 1; n <= writes; n++ {
		put(t, s, Settings{Project: fmt.Sprintf("project-%d", n)}, true)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openTestStore(t, path)
	var count int
	if err := s.db.QueryRowContext(t.Context(), "SELECT count(*) FROM audit_history").Scan(&count); err != nil || count != maxHistory {
		t.Fatalf("persistent history count = %d, %v", count, err)
	}
	items, err := s.History(t.Context(), maxHistory+1000)
	if err != nil || len(items) != count {
		t.Fatalf("History len = %d, %v", len(items), err)
	}
	for i, entry := range items {
		if want := int64(writes - i); entry.ID != want {
			t.Fatalf("entry %d has id=%d, want %d", i, entry.ID, want)
		}
	}
	if _, err := s.History(t.Context(), 0); !errors.Is(err, ErrInvalidLimit) {
		t.Fatalf("invalid limit = %v", err)
	}
}

func TestAuditFailureDoesNotPersistSettings(t *testing.T) {
	t.Parallel()
	s := openTestStore(t, filepath.Join(privateTempDir(t), "state.sqlite"))
	initial := Settings{Project: "example"}
	put(t, s, initial, true)
	// SQLite simulates an audit write failure in a disposable test database.
	_, err := s.db.ExecContext(t.Context(), `
		CREATE TRIGGER reject_audit BEFORE INSERT ON audit_history BEGIN
			SELECT RAISE(ABORT, 'audit unavailable');
		END
	`)
	if err != nil {
		t.Fatal(err)
	}
	if changed, err := s.Put(t.Context(), Settings{Project: "next"}); err == nil || changed {
		t.Fatalf("Put = changed %t, error %v", changed, err)
	}
	get(t, s, initial)
	entries, err := s.History(t.Context(), 50)
	if err != nil || len(entries) != 1 {
		t.Fatalf("History = %#v, %v", entries, err)
	}
}

func TestConcurrentDuplicateWritesAuditOnce(t *testing.T) {
	t.Parallel()
	path := filepath.Join(privateTempDir(t), "state.sqlite")
	one := openTestStore(t, path)
	two := openTestStore(t, path)
	const workers = 20
	type result struct {
		changed bool
		err     error
	}
	out := make(chan result, workers)
	var wg sync.WaitGroup
	for i := range workers {
		s := one
		if i%2 == 1 {
			s = two
		}
		wg.Go(func() {
			changed, err := s.Put(t.Context(), Settings{Project: "same-request"})
			out <- result{changed, err}
		})
	}
	wg.Wait()
	close(out)
	count := 0
	for r := range out {
		if r.err != nil {
			t.Fatal(r.err)
		}
		if r.changed {
			count++
		}
	}
	history, err := one.History(t.Context(), 20)
	if count != 1 || err != nil || len(history) != 1 {
		t.Fatalf("changed = %d; history = %#v, %v", count, history, err)
	}
}

func TestInvalidValuesLeaveStateUnchanged(t *testing.T) {
	t.Parallel()
	s := openTestStore(t, filepath.Join(privateTempDir(t), "state.sqlite"))
	for _, settings := range []Settings{
		{Project: strings.Repeat("p", 129)}, {BackupDirectory: strings.Repeat("a", 4097)},
		{Project: "name\x00"}, {Project: "line\nname"}, {BackupDirectory: "\xff"},
	} {
		if changed, err := s.Put(t.Context(), settings); changed || !errors.Is(err, ErrInvalidSettings) {
			t.Fatalf("invalid Put = %t, %v", changed, err)
		}
	}
	get(t, s, Settings{})
	if items, err := s.History(t.Context(), 10); err != nil || len(items) != 0 {
		t.Fatalf("audit = %#v, %v", items, err)
	}
}

func TestRejectsIncompatibleOrDamagedDatabase(t *testing.T) {
	t.Parallel()
	t.Run("damaged", func(t *testing.T) {
		path := filepath.Join(privateTempDir(t), "bad.sqlite")
		if err := os.WriteFile(path, []byte(strings.Repeat("bad!", 2048)), 0600); err != nil {
			t.Fatal(err)
		}
		mustRefuseOpen(t, path, nil)
	})
	t.Run("newer", func(t *testing.T) {
		path := filepath.Join(privateTempDir(t), "newer.sqlite")
		s := openTestStore(t, path)
		if _, err := s.db.ExecContext(t.Context(), "PRAGMA user_version = 999"); err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		mustRefuseOpen(t, path, ErrIncompatibleSchema)
	})
	t.Run("foreign", func(t *testing.T) {
		path := filepath.Join(privateTempDir(t), "other.sqlite")
		dsn, err := preparePath(path)
		if err != nil {
			t.Fatal(err)
		}
		db, err := sql.Open("sqlite", dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := db.Close(); err != nil {
				t.Errorf("close foreign DB: %v", err)
			}
		})
		if _, err := db.ExecContext(t.Context(), "CREATE TABLE notes (body TEXT); INSERT INTO notes (body) VALUES ('do not change')"); err != nil {
			t.Fatal(err)
		}
		mustRefuseOpen(t, path, ErrIncompatibleSchema)
		var value string
		err = db.QueryRowContext(t.Context(), "SELECT body FROM notes").Scan(&value)
		if err != nil || value != "do not change" {
			t.Fatalf("foreign DB changed: %q, %v", value, err)
		}
	})
}

func mustRefuseOpen(t *testing.T, path string, want error) {
	t.Helper()
	s, err := Open(path)
	if err == nil {
		t.Fatalf("Open unexpectedly succeeded; close: %v", s.Close())
	}
	if want != nil && !errors.Is(err, want) {
		t.Fatalf("Open error = %v, want %v", err, want)
	}
}

func TestRejectsUnsafeStatePaths(t *testing.T) {
	t.Parallel()
	root := privateTempDir(t)
	public := filepath.Join(root, "public")
	if err := os.Mkdir(public, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(public, 0755); err != nil {
		t.Fatal(err)
	}
	mustRefuseOpen(t, filepath.Join(public, "state.sqlite"), nil)

	dbPath := filepath.Join(root, "state.sqlite")
	if err := os.WriteFile(dbPath, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dbPath, 0644); err != nil {
		t.Fatal(err)
	}
	mustRefuseOpen(t, dbPath, nil)

	linkPath := filepath.Join(root, "link.sqlite")
	if err := os.Symlink(dbPath, linkPath); err != nil {
		t.Skipf("cannot create test symlink: %v", err)
	}
	mustRefuseOpen(t, linkPath, nil)

	sidecar := filepath.Join(root, "side.sqlite")
	if err := os.Symlink(dbPath, sidecar+"-journal"); err != nil {
		t.Fatal(err)
	}
	mustRefuseOpen(t, sidecar, nil)
	if _, err := os.Lstat(sidecar); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("sidecar refusal created a database: %v", err)
	}

	private := filepath.Join(root, "private")
	if err := os.Mkdir(private, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "linkdir")
	if err := os.Symlink(private, alias); err != nil {
		t.Fatal(err)
	}
	mustRefuseOpen(t, filepath.Join(alias, "state.sqlite"), nil)
}

func TestCompareAndPutAllowsExactlyOneCompetingSettingsSave(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private", "controller.sqlite")
	open := func() *Store {
		store, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := store.Close(); err != nil {
				t.Error(err)
			}
		})
		return store
	}
	first, second := open(), open()
	expected, err := first.Get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	save := func(store *Store, project string) {
		<-start
		_, err := store.PutIfUnchanged(t.Context(), expected, Settings{Project: project, BackupDirectory: "/backup"})
		results <- err
	}
	go save(first, "first")
	go save(second, "second")
	close(start)
	var accepted, stale int
	for range 2 {
		switch err := <-results; {
		case err == nil:
			accepted++
		case errors.Is(err, ErrSettingsChanged):
			stale++
		default:
			t.Fatalf("unexpected concurrent save result: %v", err)
		}
	}
	history, err := first.History(t.Context(), 10)
	if err != nil || accepted != 1 || stale != 1 || len(history) != 1 {
		t.Fatalf("accepted=%d stale=%d history=%+v err=%v", accepted, stale, history, err)
	}
}
