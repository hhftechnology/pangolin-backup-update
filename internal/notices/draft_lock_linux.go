package notices

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

const draftLockSupported = true

func lockDraftWriter(root *os.Root, name string) (*os.File, error) {
	f, err := root.OpenFile(name, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, fmt.Errorf("open notification draft lock: %w", err)
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		return nil, errors.Join(errors.New("notification draft lock must be a private regular file"), f.Close())
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errors.Join(ErrDraftBusy, f.Close())
		}
		return nil, errors.Join(fmt.Errorf("lock notification draft writer: %w", err), f.Close())
	}
	return f, nil
}

func openDraftReader(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
}
