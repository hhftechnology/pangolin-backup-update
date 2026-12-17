//go:build linux

package controller

import (
	"golang.org/x/sys/unix"
	"os"
)

func openVaultCopy(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
}
