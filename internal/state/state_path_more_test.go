package state

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOpenRefusesMorePaths(t *testing.T) {
	root := privateTempDir(t)
	for _, path := range []string{"", ":memory:", root + string(filepath.Separator), "/"} {
		if s, err := Open(path); err == nil {
			_ = s.Close()
			t.Errorf("opened %q", path)
		}
	}
	// A missing parent two levels up is not created.
	if s, err := Open(filepath.Join(root, "missing", "nested", "state.sqlite")); err == nil {
		_ = s.Close()
		t.Error("created nested state directories")
	}
	// The state path may not be a directory.
	dir := filepath.Join(root, "dir.sqlite")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if s, err := Open(dir); err == nil {
		_ = s.Close()
		t.Error("opened a directory as the state database")
	}
	// A private regular sidecar is accepted; a readable one is not.
	sidecar := filepath.Join(root, "side.sqlite")
	if err := os.WriteFile(sidecar+"-wal", nil, 0644); err != nil {
		t.Fatal(err)
	}
	if s, err := Open(sidecar); err == nil {
		_ = s.Close()
		t.Error("opened next to a readable sidecar")
	}
	// A new state directory is created privately.
	fresh := filepath.Join(root, "fresh", "state.sqlite")
	s, err := Open(fresh)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Dir(fresh))
	if err != nil || info.Mode().Perm() != 0700 {
		t.Fatalf("new state directory is not private: %v %v", info.Mode(), err)
	}
}
