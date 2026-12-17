package rescueboot

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

// The Docker suite supplies a generated, disposable baseline and local pinned
// images. The failure injection is test-only and never reaches the operator CLI.
func TestDockerRollbackAfterCandidateWrite(t *testing.T) {
	baseline := os.Getenv("PABU_TEST_ROLLBACK_BASELINE")
	if baseline == "" {
		t.Skip("requires the disposable Pangolin Docker fixture")
	}
	if err := rehearsalHost(); err != nil {
		t.Fatal(err)
	}
	docker, err := rescueDocker()
	if err != nil {
		t.Fatal(err)
	}
	archiveDigest := os.Getenv("PABU_TEST_ROLLBACK_ARCHIVE_SHA256")
	accountDigest := os.Getenv("PABU_TEST_ROLLBACK_ACCOUNT_SHA256")
	if !digestPattern.MatchString(archiveDigest) || !digestPattern.MatchString(accountDigest) {
		t.Fatal("missing fixture digests")
	}
	readBaseline := func() []byte {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(baseline, "config", "db", "db.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	pristine := readBaseline()
	work := t.TempDir()
	var boots int
	injected := errors.New("fixture failed its candidate check after a committed write")
	result, err := rehearse(t.Context(), baseline, work, archiveDigest, func(ctx context.Context, config, database, image string) (Report, error) {
		boots++
		if boots == 3 {
			data, err := os.ReadFile(database)
			if err != nil || !bytes.Equal(pristine, data) {
				return Report{}, errors.New("rollback database did not match untouched bytes before startup")
			}
		}
		proof, err := bootConfig(ctx, docker, work, config, database, archiveDigest, accountDigest, image)
		if err != nil || image != Image {
			return proof, err
		}
		db, err := sql.Open("sqlite", database)
		if err != nil {
			return Report{}, err
		}
		_, writeErr := db.ExecContext(ctx, `CREATE TABLE pabu_candidate_test_marker (id INTEGER PRIMARY KEY)`)
		if err := errors.Join(writeErr, db.Close()); err != nil {
			return Report{}, err
		}
		uri := url.URL{Scheme: "file", Path: database, RawQuery: "mode=ro"}
		reopened, err := sql.Open("sqlite", uri.String())
		if err != nil {
			return Report{}, err
		}
		var marker string
		checkErr := reopened.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE name = 'pabu_candidate_test_marker'`).Scan(&marker)
		if err := errors.Join(checkErr, reopened.Close()); err != nil {
			return Report{}, err
		}
		return Report{}, injected
	})
	if !errors.Is(err, injected) || boots != 3 || !result.SourceBoot || result.TargetBoot || !result.RollbackBoot ||
		!result.CandidateAttempted || result.CandidateUsedWorkingDatabase || !result.RollbackAttempted || !result.RollbackUsedFreshSnapshot || result.CanApply ||
		!bytes.Equal(pristine, readBaseline()) {
		t.Fatalf("isolated rollback did not verify: %+v, boots=%d, %v", result, boots, err)
	}
	t.Log("Real Pangolin candidate booted; a test-only committed SQLite write failed its follow-up check. Rollback booted 1.28.2 from untouched bytes and verified the original fixture account.")
}
