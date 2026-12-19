//go:build linux

package backup

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestSweepStageWorkspaces(t *testing.T) {
	if n, err := SweepStageWorkspaces(""); n != 0 || err != nil {
		t.Fatalf("empty stage: %d %v", n, err)
	}
	if n, err := SweepStageWorkspaces("relative"); n != 0 || err != nil {
		t.Fatalf("untrusted stage: %d %v", n, err)
	}
	dir := privateParent(t)
	for _, name := range []string{".pabu-capture-1", ".pabu-sqlite-2", ".pabu-restore-3", ".pabu-rescue-4", "keep-me", ".other"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	n, err := SweepStageWorkspaces(dir)
	if err != nil || n != 4 {
		t.Fatalf("swept %d: %v", n, err)
	}
	left, err := os.ReadDir(dir)
	if err != nil || len(left) != 2 {
		t.Fatalf("sweep removed the wrong entries: %v %v", left, err)
	}
}

func TestReviewStagedSourceRefusals(t *testing.T) {
	dir := privateParent(t)
	for _, name := range []string{"a", "b", "c"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := ReviewStagedSource(t.Context(), dir, Limits{MaxBytes: 1 << 20, MaxFiles: 2}, false); err == nil {
		t.Error("reviewed more entries than the limit")
	}
	if _, err := ReviewStagedSource(t.Context(), dir, Limits{MaxBytes: 1 << 20, MaxFiles: 3}, true); err == nil {
		t.Error("bundle review did not reserve room for the database")
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := ReviewStagedSource(cancelled, dir, DefaultLimits(), false); err == nil {
		t.Error("reviewed after cancellation")
	}
	if err := os.WriteFile(filepath.Join(dir, "bad:name"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReviewStagedSource(t.Context(), dir, DefaultLimits(), false); err == nil {
		t.Error("reviewed an unsafe entry name")
	}
	if _, err := ReviewStagedSource(t.Context(), filepath.Join(dir, "absent"), DefaultLimits(), false); err == nil {
		t.Error("reviewed a missing directory")
	}
}

func TestStagePangolinBundleBudget(t *testing.T) {
	source, _ := fixturePangolinSQLite(t)
	prepared := privateParent(t)
	for name, body := range map[string]string{"compose.yaml": "services: {}\n", "config/config.yml": "app: {}\n"} {
		path := filepath.Join(prepared, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	workspace := filepath.Join(privateParent(t), "work")
	if err := os.Mkdir(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := StagePangolinBundle(t.Context(), source, prepared, workspace, Limits{MaxBytes: 1 << 20, MaxFiles: 2}); err == nil {
		t.Error("staged a bundle with no room for its files")
	}
	if _, err := StagePangolinBundle(t.Context(), source, prepared, workspace, Limits{}); err == nil {
		t.Error("staged a bundle with an invalid budget")
	}
	empty := privateParent(t)
	other := filepath.Join(privateParent(t), "work")
	if err := os.Mkdir(other, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := StagePangolinBundle(t.Context(), source, empty, other, DefaultLimits()); err == nil {
		t.Error("staged a bundle without its Compose file")
	}
}
