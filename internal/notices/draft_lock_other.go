//go:build !linux

package notices

import (
	"errors"
	"os"
)

const draftLockSupported = false

func lockDraftWriter(_ *os.Root, _ string) (*os.File, error) {
	return nil, errors.New("notification draft locking unavailable")
}

func openDraftReader(_ *os.Root, _ string) (*os.File, error) {
	return nil, errors.New("notification draft storage unavailable")
}
