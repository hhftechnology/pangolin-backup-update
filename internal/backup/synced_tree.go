package backup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

func syncDirectory(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

// The caller must already have synced child files and directories and must
// control the destination parent. A late failure must never remove the target.
func publishSyncedTree(stage, destination string) (bool, error) {
	if err := syncDirectory(stage); err != nil {
		return false, fmt.Errorf("sync staged root: %w", err)
	}
	if err := publishRestore(stage, destination); err != nil {
		return false, fmt.Errorf("publish verified staging tree: %w", err)
	}
	if err := syncDirectory(filepath.Dir(destination)); err != nil {
		return true, fmt.Errorf("tree exists but destination parent sync failed: %w", err)
	}
	return true, nil
}
