//go:build linux

package backup

import (
	"os"
	"path/filepath"
	"testing"
)

// A zero limit means the default snapshot budget; a limit smaller than the
// database refuses it before anything is staged.
func TestSQLiteSnapshotLimits(t *testing.T) {
	source, _ := fixturePangolinSQLite(t)
	parent := privateParent(t)
	if err := StagePangolinSQLiteWithLimit(t.Context(), source, filepath.Join(parent, "default"), 0); err != nil {
		t.Fatalf("default limit: %v", err)
	}
	small := filepath.Join(parent, "small")
	if err := StagePangolinSQLiteWithLimit(t.Context(), source, small, 200); err == nil {
		t.Fatal("staged a database larger than its limit")
	}
	if _, err := os.Lstat(small); !os.IsNotExist(err) {
		t.Fatal("left a partial stage behind")
	}
	db := filepath.Join(source, filepath.FromSlash(pangolinSQLiteRelative))
	if err := validateSQLiteSourceWithLimit(db, 0); err != nil {
		t.Fatalf("default source limit: %v", err)
	}
	if err := validateSQLiteSourceWithLimit(db, 10); err == nil {
		t.Fatal("accepted a source beyond its limit")
	}
}
