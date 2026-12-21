package backup

import (
	"errors"
	"io/fs"
	"syscall"
)

func checkLinkCount(info fs.FileInfo) error {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Nlink != 1 {
		return errors.New("staging file must have exactly one link")
	}
	return nil
}
