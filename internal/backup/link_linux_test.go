package backup

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCreateRejectsHardLinkedStagingFiles(t *testing.T) {
	root := stageFixture(t)
	if err := os.Link(filepath.Join(root, ".env"), filepath.Join(root, "duplicate.env")); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(io.Discard, root, DefaultLimits()); err == nil || !strings.Contains(err.Error(), "exactly one link") {
		t.Fatalf("Create error = %v, want hard link rejection", err)
	}
}
