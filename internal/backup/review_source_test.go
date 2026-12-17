package backup

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReviewStagedSourceChecksPreparedLayoutWithoutCopies(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	if err := os.MkdirAll(filepath.Join(dir, "config"), 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("compose.yml")
	write("config/config.yml")
	limits := Limits{MaxFiles: 5, MaxBytes: 32}
	got, err := ReviewStagedSource(t.Context(), dir, limits, true)
	if err != nil || got.Entries != 3 || got.Bytes != 14 {
		t.Fatalf("bad prepared review: %+v %v", got, err)
	}
	if _, err := ReviewStagedSource(t.Context(), dir, Limits{MaxFiles: 4, MaxBytes: 32}, true); err == nil {
		t.Fatal("did not reserve space for database paths")
	}
	if _, err := ReviewStagedSource(t.Context(), dir, Limits{MaxFiles: 5, MaxBytes: 10}, true); err == nil {
		t.Fatal("did not enforce byte limit")
	}
	write("compose.yaml")
	if _, err := ReviewStagedSource(t.Context(), dir, Limits{MaxFiles: 6, MaxBytes: 32}, true); err == nil {
		t.Fatal("accepted ambiguous Compose files")
	}
	if err := os.Remove(filepath.Join(dir, "compose.yaml")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("compose.yml", filepath.Join(dir, "linked")); err != nil {
		t.Skipf("cannot create test symlink: %v", err)
	}
	if _, err := ReviewStagedSource(t.Context(), dir, Limits{MaxFiles: 6, MaxBytes: 32}, true); err == nil {
		t.Fatal("accepted symlink")
	}
}
